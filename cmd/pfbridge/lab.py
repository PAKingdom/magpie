import json
import os
import pathlib
import secrets
import socket
import ssl
import subprocess as sp
import sys
import time

base = pathlib.Path(sys.argv[1]).resolve()
os.chdir(base)
name = "pf-lab-" + secrets.token_hex(4)
os.environ["MAGPIE_WEB_KEY"] = secrets.token_hex(24)


def docker(*args, stdin=None, timeout=100):
    return (
        sp.check_output(["docker", *args], input=stdin, timeout=timeout)
        .decode()
        .strip()
    )


def req(path="privacy-model", data=None):
    js = 'const base="http://127.0.0.1:3430"; (async()=>{let a=await fetch(base+"/?k="+encodeURIComponent(process.env.MAGPIE_WEB_KEY),{redirect:"manual"});let cookie=a.headers.get("set-cookie").split(";")[0];let req=async(path,body)=>{let r=await fetch(base+path,{headers:{cookie,origin:base,"Content-Type":"application/json"},...(body?{method:"POST",body:JSON.stringify(body)}:{})});console.log(r.status,(await r.text()))};await req("/api/privacy-model",BODY)})().catch(e=>console.error(e.name))'.replace(
        "privacy-model", path
    ).replace("BODY", json.dumps(data, ensure_ascii=False))
    result = docker(
        "exec",
        "-i",
        name,
        "node",
        stdin=js.encode(),
        timeout=360 if path == "masking/preview" else 100,
    )
    print(result[:500], flush=True)
    assert result.startswith("200 ")
    return json.loads(result[4:])


def check(text, gpu):
    r = req("masking/preview", {"text": text})
    s = req()
    assert (
        s.get("running")
        and (s["device"].lower() != "cpu") == gpu
        and any(h["by"] == "model" for h in r["hits"])
        and text != r["text"]
        and bool(s.get("gpu")) == gpu
    )
    print(
        docker(
            "exec",
            "-i",
            name,
            "node",
            timeout=14 * 360,
            stdin='const base="http://127.0.0.1:3430"; (async()=>{let a=await fetch(base+"/?k="+encodeURIComponent(process.env.MAGPIE_WEB_KEY),{redirect:"manual"});let cookie=a.headers.get("set-cookie").split(";")[0];let req=async(path,body)=>{let r=await fetch(base+path,{headers:{cookie,origin:base,"Content-Type":"application/json"},...(body?{method:"POST",body:JSON.stringify(body)}:{})});let x=await r.json(); if(!r.ok || !x.hits.some(h=>h.by===\'model\'))throw Error(\'no model hit\')};for(let n of [1,16]){let ms=[];for(let i=0;i<7;i++){let text=Array.from({length:n},(_,j)=>`联系人张小明，地址是北京市海淀区测试路${OFFSET+i*20+j}号。Please confirm the delivery date. `).join(\'\');let t=performance.now();await req(\'/api/masking/preview\',{text});ms.push(Math.round(performance.now()-t))}console.log(n,ms.slice(1).join(\',\'))}})().catch(()=>process.exit(1))'.replace(
                "OFFSET", "100" if gpu else "500"
            ).encode(),
        )
    )


host = sp.Popen([str(base / "host.exe"), "host", str(base)], stderr=sp.PIPE)
try:
    assert host.stderr is not None and host.stderr.readline().strip() == b"ready"
    ctx = ssl.create_default_context(cafile="server.crt")
    try:
        with ctx.wrap_socket(
            socket.create_connection(("127.0.0.1", 18439), timeout=3),
            server_hostname="host.docker.internal",
        ) as c:
            assert not c.recv(1)
    except ssl.SSLCertVerificationError:
        raise
    except ssl.SSLError:
        pass
    print("unauthenticated rejected")
    root = "/config/cache/magpie/privacy-filter"
    pf = root + "/pf-v5-linux-amd64"
    args = []
    for src, dst in [
        ("client", "/run/pfbridge"),
        ("linux/pf-serve", pf + "/pf-serve"),
        ("client/pf-serve-vulkan", pf + "/pf-serve-vulkan"),
        ("model.gguf", root + "/privacy-filter-q8-80efc1803eda.gguf"),
    ]:
        args += ["-v", str(base / src) + ":" + dst + ":ro"]
    docker(
        "run",
        "-d",
        "--name",
        name,
        "-e",
        "MAGPIE_WEB_KEY",
        "-e",
        "MAGPIE_NO_ACCOUNTS=1",
        *args,
        "--entrypoint",
        "sh",
        sys.argv[2],
        "-ec",
        'mkdir -p /config/magpie; printf \'%s\' \'{"redact":true,"redactPersonal":true,"redactModel":true,"redactModelName":"privacy-filter"}\' > /config/magpie/settings.json; exec /magpie web --gateway --no-open --addr 127.0.0.1:3430',
    )
    time.sleep(3)
    req()
    check("我叫张小明，住在北京市海淀区中关村大街123号。", True)

    def sample(label):
        pid = sp.check_output(
            [
                "powershell.exe",
                "-NoProfile",
                "-Command",
                f"Get-CimInstance Win32_Process -Filter \"ParentProcessId={host.pid} AND Name='pf-serve-vulkan.exe'\" | Select-Object -ExpandProperty ProcessId",
            ],
            timeout=10,
        ).strip()
        mem = (
            sp.check_output(
                [
                    "nvidia-smi",
                    "--query-gpu=memory.used",
                    "--format=csv,noheader,nounits",
                ],
                timeout=10,
            )
            .decode()
            .strip()
        )
        print(label, "worker", pid, "GPU total used MiB", mem, flush=True)
        return pid

    old = sample("loaded")
    assert old
    time.sleep(62)
    assert not sample("idle")
    # Magpie keeps the first client connected. A second authenticated helper
    # must still complete its handshake and acquire the idle GPU slot.
    ctx.load_cert_chain("client/client.crt", "client/client.key")
    with ctx.wrap_socket(
        socket.create_connection(("127.0.0.1", 18439), timeout=3),
        server_hostname="host.docker.internal",
    ) as second:
        second.settimeout(60)
        with second.makefile("rb") as stream:
            assert json.loads(stream.readline(4096))["gpu"]
    time.sleep(1)
    assert not sample("second client disconnected")
    fresh = req(
        "masking/preview",
        {"text": "请给王小华寄包裹，地址是北京市西城区复兴门大街257号。"},
    )
    assert any(h["by"] == "model" for h in fresh["hits"]) and req().get("gpu")
    new = sample("reloaded")
    assert new and new != old
    host.terminate()
    host.wait()
    time.sleep(1)
    check("联系人李小华，住在上海市浦东新区世纪大道88号。", False)
finally:
    if host.poll() is None:
        host.terminate()
        host.wait()
    sp.run(["docker", "rm", "-fv", name], stdout=sp.DEVNULL, check=True)
