# AutoDL CLI · Windows x64

这是独立开发的 AutoDL 容器实例 Pro 命令行工具。直接运行 `autodl.exe` 即可，不依赖 Python、WSL 或 Colab。支持 PowerShell 和 CMD。普通容器实例和弹性部署使用不同接口，本工具只管理 Pro 实例。

[官方 Pro API](https://www.autodl.com/docs/instance_pro_api/)规定需要个人实名认证或企业认证。余额来自[通用 API](https://www.autodl.com/docs/common_api/)。本工具与 AutoDL 官方无隶属关系。

## 快速开始

如果使用便携包，请完整解压，并在 PowerShell 中把以下命令的 `autodl` 写成 `.\autodl.exe`。已加入用户 PATH 的版本可以在任意目录运行。

~~~powershell
autodl --help
autodl login
autodl list
autodl balance
~~~

在 AutoDL 控制台的「账号 → 设置 → 开发者 Token」中获取 Token，粘贴到本机登录提示后按回车。输入时不回显。CLI 通过读取一条实例列表验证身份，验证成功后才保存登录。请勿把真实 Token 写在命令参数、脚本、聊天消息或 Git 仓库里。

如果已经使用 `autodlctl`，可改用下列命令导入原配置。CLI 仅读取指定 JSON 的 `token` 字段，原文件不变。把路径改成自己的文件地址。

~~~powershell
autodl login --from-config C:\path\to\autodlctl\config.json
~~~

## 日常管理

命令可用完整的 `pro-…` 实例 ID 或唯一的完整备注名。重名时请指定 ID。以下示例中的「训练机」代表你自己已有的实例。以 `pro-` 开头且符合 ID 格式的值优先作为 ID。

| 任务 | 命令 |
|---|---|
| 列出实例，自动读取所有页 | `autodl list` 或 `autodl sessions` |
| 只看运行中的实例 | `autodl list --status running` |
| 指定页码 | `autodl list --page 2 --page-size 10` |
| 查询是否开机 | `autodl status 训练机` |
| 查看 GPU、内存、磁盘和服务地址 | `autodl show 训练机` |
| GPU 模式开机，等待就绪 | `autodl start 训练机 --wait` |
| 等待指定状态 | `autodl wait 训练机 --for running --wait-timeout 5m` |
| 关机保留实例，等待完成 | `autodl stop 训练机 --wait` |
| 保存私有镜像 | `autodl save-image 训练机 --name experiment-v1` |
| 查看私有镜像及保存进度 | `autodl images` |
| 查看余额、代金券和累计消费 | `autodl balance` |

`start`、`stop` 也支持 `on`、`off`。不加 `--wait` 时，接口返回成功只表示远端已接受请求。等待超时或按 Ctrl+C 会结束本地等待，已提交的操作可能继续执行。遇到网络中断，请先用 `list`、`status` 或 `images` 核实结果。

## 创建与释放

运行 `autodl gpus` 或 `autodl gpus 4090` 查看常见型号、简写和规格 ID。`autodl images --public` 列出官方附录的公共镜像快照。这两项离线可用，资料日期为 2026-12-16，实际库存和镜像可用性以平台为准。附录外的新规格可以用 `--gpu-id` 传入。

下面的命令仅做离线预览，不登录、不申请资源。

~~~powershell
autodl new --gpu h800 --count 1 --image base-image-l2t43iu6uk --cuda 11.8 --name 训练机 --dry-run
autodl start pro-example --dry-run
autodl stop pro-example --dry-run
autodl release pro-example --dry-run
~~~

- 创建支持 `new` 和 `create`。`--count` 为 1 至 4，`--disk` 为额外的系统盘容量 0 至 500 GB。`--cuda 11.8` 和 `--cuda 118` 等价。`--region westDC3,beijingDC2` 限定候选地区，省略时由平台调度。
- 去掉 `--dry-run` 后，创建和开机可能产生费用。Pro API 只支持按量创建与 GPU 模式开机。创建和开机可以传 `--start-command`。启动命令失败后实例仍可能继续计费，预览中隐藏启动命令内容。
- 创建、开机、关机、保存镜像默认要求交互确认。非交互或 JSON 模式需明确加 `--yes`。`--dry-run` 始终优先，涉及现有实例时需用完整 ID。
- 永久释放可能导致数据丢失。先备份并关机，再执行 `autodl release 完整实例ID`，按提示输入同一 ID。脚本必须用 `--confirm 完整实例ID`。服务端状态必须是 `shutdown` 或 `stopped`，工具不会代为关机。`--yes` 无法授权释放。

## SSH、命令和文件

~~~powershell
autodl ssh 训练机 --print
autodl ssh 训练机
autodl exec 训练机 -- nvidia-smi
autodl exec 训练机 -- python /root/train.py --epochs 3
autodl upload 训练机 .\train.py /root/train.py
autodl download 训练机 /root/result.csv .\result.csv
autodl jupyter 训练机
autodl jupyter 训练机 --open
~~~

SSH 系列命令调用 Windows 的 `ssh.exe` 和 `scp.exe`。使用本机密钥或按 OpenSSH 提示输入实例密码，请核对首次连接的主机指纹。CLI 不输出实例密码，也不执行 API 返回的命令字符串。`exec` 逐个引用远端程序参数，保留退出码。需要管道时请显式运行远端 `sh -lc`。文件传输可能覆盖已有文件。目录请加 `-r`，远端路径使用绝对路径，仅允许字母、汉字、数字、斜杠、点、下划线和横线。

`jupyter` 默认显示不带 Token 的地址。`--open` 会把带有临时授权信息的链接交给本机默认浏览器，浏览器可能保留历史记录。仅接受经校验的 `*.autodl.com` 连接地址，不能使用时请从控制台核实。

## 多账号与脚本

~~~powershell
autodl account list
autodl account alias default work
autodl login lab@example.org
autodl account switch work
autodl account current
autodl --account lab@example.org list --json
autodl logout work
~~~

- `login` 等同于 `account add`。省略名称时依次使用 `default`、`account-2` 等名称。同一 Token 再次登录会复用对应账号。邮箱是自选本地标签，接口没有提供已验证邮箱。更新名称对应的凭据请明确运行 `autodl login 名称 --replace`。
- 账号选择优先级依次是 `--account`、当前进程的 `AUTODL_TOKEN`、上次选中的账号。环境变量不会被自动写入磁盘。脚本可通过安全的秘密管理工具把单个 Token 用管道传给 `autodl login --token-stdin`。
- 使用 Windows 用户级 [DPAPI](https://learn.microsoft.com/windows/win32/api/dpapi/nf-dpapi-cryptprotectdata) 加密整个账号文件，默认位置是 `%LOCALAPPDATA%\autodl-cli\accounts.dat`。使用绝对路径 `AUTODL_HOME` 可隔离配置。请勿分享该文件。`logout` 仅删除本地对应记录，不撤销服务端 Token，也不会停止实例。
- `--json` 支持查询、管理、账号和离线预览，错误写标准错误流。`balance --json` 保留 API 的整数单位，除以 1000 为元。SSH 的 `--json` 只输出连接信息。`exec`、`upload` 和 `download` 使用 OpenSSH 原始流。
- `--timeout 30s` 设置每次请求的超时。正常退出码为 0，操作失败为 1，用法错误或未确认操作为 2，Ctrl+C 为 130。远端命令退出码由 OpenSSH 传回。

## 本地构建和验证

使用 Windows x64 和 Go 1.26.4 或兼容版本，在项目根目录打开 PowerShell。

~~~powershell
go test ./...
go vet ./...
.\tools\build.ps1
~~~

打包脚本会运行单元测试、回环 HTTPS 测试、Windows 加密和跨进程账号测试，输出便携 ZIP 与校验文件到 `dist`。测试使用临时目录和合成数据，不申请云资源。真实登录、费用和远端运行结果请在自己的账号中核对。

本项目使用 GNU GPL 第 3 版（仅此版本），详见 `LICENSE`。依赖各自遵循原许可证，随包附上第三方声明。
