# OCGo Relay

macOS 菜单栏小工具：把 OpenCode Go 订阅变成本机的 OpenAI / Anthropic 兼容端点，供 Claude Code、Codex、Pi、OpenCode 或其他支持对应协议的客户端使用。

## 环境

- macOS（Apple Silicon）
- [mise](https://mise.jdx.dev/)：按仓库里的 `.mise.toml` 安装 Go 与 NSGo

## 构建与运行

```bash
make deps     # 安装 .mise.toml 里的工具
make test     # 运行测试
make build    # 构建 macOS App 到 dist/
make run      # 构建并打开 App
make dev      # 开发模式（热重载）
```

构建产物位于 `dist/OCGoRelay-0.1.0-macos_arm64/OCGoRelay.app`。

## 首次使用

1. 点击菜单栏的 OCGo Relay 图标。
2. 选择「添加 OpenCode Go 密钥…」，粘贴在 OpenCode Console → API keys 创建的个人密钥（以 `oc_sk_` 开头）。
3. 点击「验证并保存」。验证通过后代理会自动启动。
4. 之后可以在面板顶部开关代理；在面板或右键菜单里选择「OpenCode Go 密钥…」可以更换密钥；勾选「登录时启动」随系统登录自动运行。

密钥保存在 macOS 钥匙串中，不会写入日志或配置文件。

## 客户端接入

本地端点默认是 `http://127.0.0.1:8787`，只监听本机回环地址。

### OpenAI 兼容客户端

- Base URL：`http://127.0.0.1:8787/v1`
- API Key：任意非空值（网关会用已保存的 OpenCode Go 密钥替换）

支持的路径：

- `POST /v1/chat/completions`
- `POST /v1/responses`
- `GET /v1/models`

### Anthropic / Claude Code

```bash
export ANTHROPIC_BASE_URL=http://127.0.0.1:8787/anthropic
export ANTHROPIC_AUTH_TOKEN=local
```

端点：`POST /anthropic/v1/messages`（也兼容 `POST /v1/messages`）。

## 托盘菜单

- 左侧点击图标：打开控制面板，可启停代理、复制本地端点、管理密钥、设置登录时启动、打开日志或退出。
- 右侧点击图标：原生菜单，提供启动/停止代理、复制本地端点、设置密钥、登录时启动、打开日志和退出。

## 会话与隐私

- 客户端自带的 `x-opencode-session` 或原生会话头会原样转发；缺少时会按对话内容生成稳定的会话 ID，供 OpenCode Go 做路由与提示词缓存。
- 日志只记录请求时间、方法、路径、状态码和耗时，不保存提示词或响应正文。
- 应用只监听 `127.0.0.1`；不要把本地端点暴露到公网或分享给第三方，OpenCode 的服务条款不允许转售或共享账号密钥。

## 当前范围

只包含托盘控制、密钥管理和反向代理；不包含额度面板、多账号池、模型路由或远程访问。
