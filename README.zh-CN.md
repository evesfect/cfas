<h1 align="center">CFAS：完全公平的智能体调度器</h1>

<p align="center">
  <img width="320" height="384" alt="CFAS 插图" src="https://github.com/user-attachments/assets/6a38fa67-fcee-4b44-bced-7aef03df9357" />
</p>

<p align="center">
  让多个智能体并行协作、互不冲突，适用于只有一个工作树且共用构建和测试流程的项目，尤其是游戏引擎项目。
  <br />
  <a href="#安装">安装</a> · <a href="#快速入门">快速入门</a>
</p>

<p align="center">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-666666?labelColor=333333" alt="MIT 许可证" /></a>
  <a href="https://github.com/evesfect/cfas/releases"><img src="https://img.shields.io/badge/release-v0.1.0-666666?labelColor=333333" alt="v0.1.0" /></a>
  <img src="https://img.shields.io/badge/engine-Unity-666666?labelColor=333333&amp;logo=unity" alt="Unity" />
</p>

<p align="center">
  <a href="README.md">English</a> · 简体中文
</p>

<p align="center">
<em>并行编写代码、批量编译、串行运行测试</em>
</p>

---
- **每个任务平均编译不到 1 次**：将多个智能体的编译和运行时测试请求合并处理
- **不额外调用大语言模型**：采用确定性调度，无需专门的协调智能体
- **共享工作树**：每个任务可声明对资源的占用，避免并行工作时发生冲突
- **用户优先或智能体优先**：控制智能体何时可以打断你的工作
- **按需启用协作**：按项目启用，每个智能体可自行选择是否注册
<br/><br/>
<p align="center">
  <img width="514" height="211" alt="CFAS 界面示意图" src="https://github.com/user-attachments/assets/07f1ca7e-e6aa-4548-8a5e-d53f63196363" />
</p>

## 安装

**Windows x64（PowerShell）**

```powershell
irm https://github.com/evesfect/cfas/releases/latest/download/install.ps1 | iex
```

安装后，请打开一个新的终端。

**Linux x64**

```bash
curl -fsSL https://github.com/evesfect/cfas/releases/latest/download/install.sh | sh
```

如有需要，将 `~/.local/bin` 加入 `PATH`。

## 前置条件

- 在 Unity 中关闭 Auto Refresh（自动刷新）。
- 安装 Unity Pipeline 包。
- 确保可通过 `PATH` 找到 Unity CLI。
- 在智能体客户端中将 CFAS 钩子设为可信。

## 快速入门

1. 在项目的 Git 仓库中运行 `cfas init`。
2. 在智能体中使用 `/cfas-setup` 技能（Codex 中用 `$cfas-setup`），为项目生成 CFAS 配置。
3. 运行 `cfas` 打开终端界面（TUI）并在后台启动服务。要停止服务，请运行 `cfas down`。
4. 在 Claude Code 中使用 `/cfas`，或在 Codex 中使用 `$cfas`，将当前智能体会话注册到 CFAS。
5. 在终端界面中监控和管理 CFAS。

## 文档

- [配置、命令和故障排查（英文）](docs/development.md)
- [引擎控制和任务决策（英文）](docs/development.md#engine-controls-and-task-decisions)

## 开发

安装 Go 1.27 或更高版本，以及 Git、Bash 和 GNU Make，然后运行：

```bash
git clone https://github.com/evesfect/cfas.git
cd cfas
make build
make test
```

二进制文件生成在 `bin/` 目录中。有关 CI 检查和发布打包，请参阅[开发指南（英文）](docs/development.md)。

## 许可证

CFAS 采用 [MIT 许可证](LICENSE)。
