# ScriptPanel

[English](#english) · [简体中文](#简体中文)

## English

ScriptPanel turns YAML workflows into desktop tools. A rule defines the buttons, forms, and steps for a task. You can run the same rule from the native desktop app or the command line on Windows, macOS, and Linux.

- **Load rules** from a YAML file, a local folder, or a GitHub repository. Private repositories support token authentication.
- **Build workflows** that prompt for input, run commands, download files, or update environment variables. A rule can also define rollback steps for failures or cancellations.
- **Launch one tool directly** by creating a shortcut for its rule. It opens in its own window with just that rule’s functions.

Open `scriptpanel-gui` and choose **Open rule** to load a YAML file. From the CLI, `scriptpanel list --rules ./rules` lists the tools and functions in a folder. [YAML rule reference (in Chinese)](设计.md)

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

![ScriptPanel 中文主窗口，选中的项目归档规则提供打包、解压和查看条目的功能](docs/screenshots/panel-zh.png)

<details>
<summary>查看创建压缩包的表单</summary>

![创建压缩包的表单，包含源目录、保存目录、压缩包名称和格式](docs/screenshots/form-zh.png)

</details>
