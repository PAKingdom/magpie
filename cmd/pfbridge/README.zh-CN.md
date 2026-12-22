# Magpie PFBridge · Windows x64 预发布版

适用于 Windows Docker Desktop（WSL 2、Linux amd64 容器）里无法使用 Vulkan 的 Magpie。Windows 运行官方 pf-v5 推理程序，Docker 负责脱敏、OCR 和 CPU 回退。已测试 0.1.6651-strict.1 与 RTX 2070。需要 Windows Vulkan 驱动、Docker Desktop 和约 1.7 GB 额外空间。仅支持默认缓存路径和匹配的 Q8 权重。

## 安装与验证

用 `Get-FileHash .\Magpie-PFBridge-Setup-x64.exe` 对照 SHA256SUMS。安装包未做 Authenticode 签名。普通用户双击安装，程序会注册到当前用户的已安装应用并设置登录启动。模型优先从 magpie 容器复制，缺失时从 Hugging Face 下载。Windows 程序从 GitHub 获取。可设置 `HTTPS_PROXY` 或通过 `PFBRIDGE_ASSETS` 指定含 `model.gguf` 和 `win/pf-serve-vulkan.exe` 的本机目录。所有资源均校验固定哈希。

```powershell
$dir = "$env:LOCALAPPDATA\MagpiePFBridge"
& "$dir\PFBridge.exe" status
& "$dir\PFBridge.exe" test
& "$dir\PFBridge.exe" benchmark
```

基准测试会额外启动一个模型进程，建议在空闲时运行。报告包括首次加载、短长文本延迟、推理进程内存及 CPU 时间。整卡显存依赖 nvidia-smi，包含其他进程。便携包解压后运行 ` .\pfbridge.exe install --portable C:\PFBridgeLab`，使用当前用户可写的全新绝对目录。之后所有命令都带同一个 `--portable` 参数。便携版需手动 `start`，不会登记登录启动。

## 接入 Docker

先在 Magpie 隐私设置中安装 Privacy Filter、启用脱敏、选择自动设备。安装程序只生成独立覆盖文件。进入原 Compose 目录，保留原项目名和全部配置文件，确认服务名为 magpie。以下示例假定原文件为 compose.yaml。

```powershell
docker compose -f compose.yaml -f "$dir\compose.pfbridge.yaml" config --quiet
```

核对两个只读挂载，确认可以中断网关并切换到独立会话后，再执行以下命令。每次重新部署都需保留覆盖文件。

```powershell
docker compose -f compose.yaml -f "$dir\compose.pfbridge.yaml" up -d --no-deps --pull never magpie
```

在隐私预览使用虚构姓名和地址，确认命中且设备为 Vulkan。空闲 60 秒释放显存，下次未缓存推理会重新加载。界面可能保留上次的设备名。宿主不可达时由 Magpie 决定 CPU 回退，不能保证故障中的请求一定成功。模型不会识别所有敏感信息。

## 安全与卸载

宿主只监听 127.0.0.1 的 18439 端口，通过 TLS 1.3 双向认证，Windows 进程会接触原文。勿共享证书和私钥。证书在启动及连接间定期检查，临近到期时自动续期。`start`、`stop`、`repair` 可管理桥接。更新 pf-v5 前复核模型哈希及路径。

先使用原始 Compose 文件去掉覆盖挂载并重建 magpie 服务，确认 CPU 可用。之后在 Windows 已安装的应用卸载或运行 `PFBridge.exe uninstall`。加 `--keep-model` 保留权重。卸载不修改 Docker 卷。若安装中断，检查目录后使用 `repair`。本工具来自分叉仓库的 `feat/strict-routing`，独立发布，不影响主程序 Latest。
