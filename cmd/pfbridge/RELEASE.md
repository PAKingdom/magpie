# Magpie PFBridge v0.1.0-beta.1 · Windows x64

[中文说明](https://github.com/Pakingdom/magpie/blob/pfbridge-v0.1.0-beta.1/cmd/pfbridge/README.zh-CN.md) · [English guide](https://github.com/Pakingdom/magpie/blob/pfbridge-v0.1.0-beta.1/cmd/pfbridge/README.md) · [Source on feat/strict-routing](https://github.com/Pakingdom/magpie/tree/feat/strict-routing/cmd/pfbridge)

For Magpie users running Linux containers on Windows Docker Desktop (WSL 2) where Vulkan inside the container cannot see the GPU. PFBridge runs Magpie's pf-v5 OpenAI Privacy Filter Q8 helper on the Windows GPU. Docker retains its local CPU path. This optional add-on leaves the gateway image unchanged.

1. Verify the Windows x64 Setup executable against `SHA256SUMS`. Run it as your normal Windows user. The model and official helper are separate downloads or verified local copies. Allow about 1.7 GB for the Windows copy plus staging space.
2. Run `& "$env:LOCALAPPDATA\MagpiePFBridge\PFBridge.exe" test` and `& "$env:LOCALAPPDATA\MagpiePFBridge\PFBridge.exe" benchmark`. Review the generated Compose override before applying it. Applying or removing the mounts recreates the Magpie container and briefly interrupts service. Do this from an independent session.
3. Verify the GPU in Privacy settings and try a synthetic masking preview. The GPU worker exits after 60 seconds without requests. The next uncached inference reloads it. The first request can be slower.

Tested with Magpie 0.1.6651-strict.1, pf-v5 and GeForce RTX 2070. The Windows host sees plaintext in memory. Traffic uses TLS 1.3 with mutual certificate authentication over Docker Desktop's host connection. Keep the keys private. No Windows code-signing certificate is bundled. Other helper versions and GPU configurations need validation.

## 中文

适用于 Windows x64 上的 Docker Desktop 用户。容器内 Vulkan 看不到显卡时，可由 Windows 本机运行 OpenAI Privacy Filter，Magpie 继续负责脱敏和 CPU 回退。只加速文本隐私模型，图片 OCR 仍在容器运行。

校验安装包后，以普通用户安装。运行 `test` 和 `benchmark`，按中文说明检查并应用 Compose 覆盖文件。增删挂载会短暂中断网关。Windows 进程会在内存中处理原文，请保护本机证书。空闲 60 秒后卸载 GPU 模型，下一次未命中缓存的请求会重新加载。首次使用请先用虚构信息验证。此版本为预发布版。
