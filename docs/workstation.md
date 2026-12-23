# Windows 生产节点

## 免安装版（推荐）

1. 在 Windows x64 工作站下载工作流 Package Windows workshop 的 `Print3D-Desktop-Windows-x64`，解压到本机，双击 `Print3D.exe`。程序自带 Python、模型处理库及刻字字体，无需运行安装脚本。首次启动需要等待解包。
2. 已有配置时点击「导入旧配置」，选择原目录中的 `edge-agent\node.json`。首次配置请填写节点令牌、AI 地址和模型名，使用「选择文件」指定拓竹 Studio 程序和三个预设。具体字段说明见下方第 3–5 步。拓竹 Studio 仍需在工作站单独安装。
3. 点击「检查配置」，根据提示补齐缺失项。检查仅验证本地配置，不会连接站点、调用 AI 或领取工单。点击「启动节点」后才开始领取任务。停止时请等当前工单结束再关闭窗口，同一工作站只启动一个节点。

「保存配置」和「启动节点」会将配置保存在 `%LOCALAPPDATA%\Print3D\node.json`，原目录中的配置保持不变。配置含令牌和密钥，请勿分享。换版本时请先停止节点并退出，再替换 EXE 并重新启动节点。自动识别底座需要新版节点，旧节点无法领取这类精修工单。

## 脚本版安装与配对

1. 在 Windows x64 工作站安装 Python 3.12 x64（含 py 启动器）和拓竹 Studio。下载 GitHub Actions 的 Package Windows workshop 对应版本的 Print3D-Windows-x64 压缩包，在仅操作员可读写的目录完整解压，保留 server 与 edge-agent 的相对位置。
2. 进入 `edge-agent` 文件夹，双击 `Install.cmd`，或在 PowerShell 中运行 `.\Install.cmd`。安装程序用包内的 wheels 创建独立环境，重复安装会保留 `node.json`。看到 `Installation complete` 后再配置节点。旧包若提示 `Install.ps1` 未签名，可将新版 `Install.cmd` 复制到旧包的 `edge-agent` 目录运行，无需更改 PowerShell 执行策略。
3. 在站点「系统配置 → PC 节点」生成并复制节点令牌，填入本机 `node.json` 的 `token`。它独立于管理令牌，重置会立即使旧令牌失效。更换节点前取消未完成派单。
4. 填写 `ai`（含 /v1 的兼容服务地址）、`model` 和 `ai_key`。只允许 HTTPS 或本机回环 HTTP。节点向 /chat/completions 发送网格统计、目标高度和管理员提示词。不要在提示词中写入顾客信息。订单文件和刻字在工作站处理。请勿上传配置或分享密钥。
5. 在 `studio` 填写实际可执行文件路径。`machine`、`process`、`filament` 分别指向已在本机验证过的 X2D、工艺、耗材完整 JSON 预设，使用绝对路径和正斜杠。先用样件按 [Studio 命令行说明](https://github.com/bambulab/BambuStudio/wiki/Command-Line-Usage) 确认该版本能导出含单盘 G-code 的 3MF。仅含继承项的配置可能无法独立使用。
6. 在 PowerShell 中运行 `.\Start.cmd --check` 检查环境、路径和配置格式。该命令不领取订单、不调用 AI、不连接打印机。检查通过后双击 `Start.cmd`，保持窗口开启。节点每 10 秒主动领取一个任务，无需开放入站端口。首次使用请用获授权的测试件验证参数和尺寸。

## 启动时提示找不到路径

先将完整压缩包解压到可写目录。确认 `Start.cmd`、`Install.cmd`、`workshop.py` 和 `wheels` 位于同一个 `edge-agent` 文件夹。旧版可单独下载 `Print3D-Windows-launchers`，把其中两个 CMD 文件复制到该目录，保留原有 `node.json`。

启动器会显示实际工作目录。若缺少 `.venv\Scripts\python.exe` 或解释器无法运行，启动器会调用本目录的离线安装程序修复。若提示找不到 Python，请先安装 Python 3.12 x64 并启用 Python Launcher，再运行 `.\Start.cmd --check`。首次安装后请先填写新生成的 `node.json`。

## 审核与重做

- 打开「订单履约 → 订单步骤 → 建模与审核」。检查当前模型，必要时点击「上传模型」替换 GLB 或 STL，审核通过后再进入精修。
- 在「精修」点击「PC 智能精修」。调整要求可留空，也可以写「保留发丝细节」等。节点测量网格截面并由 AI 判断是否去底，自动选择合并精度和平滑次数，修复法向及小孔，融合标准底座、艺术字和二维码槽。无需输入切除比例。底座边界不清、AI 与测量不符时停止处理，保留原件。可修正模型后重新上传，也可直接上传已精修文件。
- 下载或预览精修结果。需要调整时修改提示词重做。精修审核通过后点击「PC 自动切片」。输入应为毫米 STL 或米制 GLB。AI 在限定范围调整层高、壁数和填充，保留支撑，Studio 生成单盘 3MF。下载当前文件，在 Studio 检查打印机、耗材、首层、支撑、方向和预估用量再通过审核。
- 现场确认空床，用官方 Studio 启动，后台登记开打、完成及清床。节点不登录拓竹账号，不发送打印命令，不自动判定设备状态。
- 电脑断网或任务超时，先查看回传状态，再取消并重新派单。取消后旧任务无法回传，已经发出的 AI 请求可能计费。未返回新文件时原成果保留。任务运行中管理端暂锁相关生产操作，防止混用版本。
