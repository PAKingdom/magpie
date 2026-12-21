# Magpie PFBridge for Windows x64

[中文说明](README.zh-CN.md) · Optional beta from the `feat/strict-routing` fork branch. For Docker Desktop with WSL 2 when Linux Vulkan cannot access the Windows GPU. Tested on Magpie 0.1.6651-strict.1 and RTX 2070. Requires Windows Vulkan, Linux amd64 containers, pf-v5, default cache paths and about 1.7 GB extra storage.

## Install

Compare `Get-FileHash .\Magpie-PFBridge-Setup-x64.exe` with SHA256SUMS. The executable lacks Authenticode signing. Double-click as a regular user to register login startup and Windows uninstall. The installer checks the model in container `magpie`, then downloads missing files from Hugging Face and GitHub with pinned hashes. Use `HTTPS_PROXY` if needed. For offline provisioning point `PFBRIDGE_ASSETS` to a trusted directory containing `model.gguf` and `win/pf-serve-vulkan.exe`.

```powershell
$dir = "$env:LOCALAPPDATA\MagpiePFBridge"
& "$dir\PFBridge.exe" status
& "$dir\PFBridge.exe" test
& "$dir\PFBridge.exe" benchmark
```

Benchmark starts a separate worker. Run while idle. It reports startup time, warm short and long inference timings, CPU time, process memory and whole-device VRAM where nvidia-smi is available. The last metric includes other processes.

For portable use, extract the ZIP and run `.\pfbridge.exe install --portable C:\PFBridgeLab` with a new absolute directory under a writable parent. Append the same `--portable` option to every command. Start manually with `start`. Portable mode skips registry changes.

## Docker integration and rollback

Enable masking and install Privacy Filter in Magpie with automatic device selection. Review the generated `compose.pfbridge.yaml` with two read-only mounts. Keep the original Compose project name and all base files. These examples assume one base file and service `magpie`.

```powershell
docker compose -f compose.yaml -f "$dir\compose.pfbridge.yaml" config --quiet
```

Only after approving downtime and moving to an independent session, apply the override. Include it on future deployments.

```powershell
docker compose -f compose.yaml -f "$dir\compose.pfbridge.yaml" up -d --no-deps --pull never magpie
```

Check Vulkan and synthetic name/address masking in Privacy preview. After 60 idle seconds the GPU worker exits. The next uncached inference reloads it. The UI can retain the previous device label. Magpie handles CPU fallback. A failure can still interrupt a request. Masking can miss sensitive data.

Windows sees plaintext in memory. The host uses mutual TLS 1.3 on IPv4 loopback port 18439. Keep keys private. The host checks renewal at startup and periodically between sessions. Manage with `start`, `stop` and `repair`. Revalidate paths and hashes before changing helper versions.

Recreate just Magpie with the original Compose files without the override before uninstalling. Verify CPU masking. Use Installed Apps or `PFBridge.exe uninstall` with optional `--keep-model`. Docker volumes remain untouched.

## Build and test

Run `./cmd/pfbridge/package.ps1` in PowerShell from the fork root with Go from go.mod and an empty dist/pfbridge. The package embeds the Linux client. To run `python cmd/pfbridge/lab.py DIR IMAGE_ID` on Windows with NVIDIA, use a disposable portable directory, copy its PFBridge.exe to host.exe, and copy the matching Linux CPU helper to linux/pf-serve. Keep port 18439 free. The lab creates a temporary Docker container, verifies mutual authentication, GPU masking, idle unload, reload and CPU fallback. Delete the lab-only copies before portable uninstall.
