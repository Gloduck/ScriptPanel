# ScriptPanel

[English](#english) · [简体中文](#简体中文)

## English

ScriptPanel turns YAML workflows into desktop tools. A rule defines the buttons, forms, and steps for a task. You can run the same rule from the native desktop app or the command line on Windows, macOS, and Linux.

- **Load rules** from a YAML file, a local folder, or a GitHub repository. Private repositories support token authentication.
- **Build workflows** that prompt for input, run commands, download files, or update environment variables. A rule can also define rollback steps for failures or cancellations.
- **Launch one tool directly** by creating a shortcut for its rule. It opens in its own window with just that rule’s functions.

Open `scriptpanel-gui` and choose **Open rule** to load a YAML file. From the CLI, `scriptpanel list --rules ./rules` lists the tools and functions in a folder. [YAML rule reference (in Chinese)](设计.md)

Set `web.password` in the `scriptpanel.json` beside the executable and run `scriptpanel web` (or `web start`). It starts in the background and prints the address, normally `http://127.0.0.1:8080`. Sign in as `admin` and choose a rule source, or pass `--rules ./rules` at startup. Commands and the file picker use the server's filesystem.

Use `scriptpanel web status`, `stop`, or `restart` with the same `--config FILE` if specified. Restart reads the current configuration and uses the options on that command. Each user and configuration has a separate instance under `cache/web/` beside the application. All instances of that installation write to `scriptpanel-web.log` there beside the executable. `scriptpanel web logs` prints the last 50 lines. Add `-f` to follow until Ctrl+C. For a terminal or a service manager, use `scriptpanel web --foreground` and stop it from that terminal or manager.

![The English ScriptPanel window showing a local rule for creating, extracting, and inspecting archives](docs/screenshots/panel-en.png)

<details>
<summary>See the archive creation form</summary>

![The archive form with controls for the source folder, destination folder, archive name, and format](docs/screenshots/form-en.png)

</details>

## 简体中文

ScriptPanel 可以把 YAML 工作流变成桌面工具。一份规则定义任务的按钮、表单和执行步骤，同一份规则可以在 Windows、macOS 和 Linux 上通过桌面界面或命令行运行。

- 从 **YAML 文件、本地目录或 GitHub 仓库** 加载规则。私有仓库支持使用 Token 访问。
- 用 **表单** 收集参数，再运行命令、下载文件或设置环境变量。规则也可以为失败或取消的任务定义回滚步骤。
- 为规则创建 **快捷方式**，双击即可打开只显示这条规则功能的独立窗口。

启动 `scriptpanel-gui`，点击 **打开规则** 选择 YAML 文件。在命令行运行 `scriptpanel list --rules ./rules` 可以列出目录中的工具和功能。[规则编写规范](设计.md)

在程序旁的 `scriptpanel.json` 中设置 `web.password`，运行 `scriptpanel web`（或 `web start`）即可在后台启动并打印地址，默认为 `http://127.0.0.1:8080`。用默认账号 `admin` 登录后选择规则来源，也可在启动时指定 `--rules ./rules`。命令在服务端执行，文件选择器浏览服务端目录。

使用 `scriptpanel web status`、`stop`、`restart` 查看、停止或重启实例。启动时指定过 `--config FILE`，管理时请指定同一配置。重启读取最新配置和本次命令参数。不同用户和配置的实例状态保存在软件旁的 `cache/web/`，该安装下的后台实例共用软件旁的 `scriptpanel-web.log`。`scriptpanel web logs` 显示最近 50 行，添加 `-f` 持续查看，按 Ctrl+C 退出查看。终端调试或接入服务管理器时可用 `scriptpanel web --foreground`，由终端或服务管理器停止它。

![ScriptPanel 中文主窗口，选中的项目归档规则提供打包、解压和查看条目的功能](docs/screenshots/panel-zh.png)

<details>
<summary>查看创建压缩包的表单</summary>

![创建压缩包的表单，包含源目录、保存目录、压缩包名称和格式](docs/screenshots/form-zh.png)

</details>
