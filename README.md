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
make run      # 构建，先退出已运行的实例，再打开 dist/ 里的 App
make install  # 构建并替换 /Applications/OCGoRelay.app 后启动
make dev      # 开发模式（热重载）
```

`make run` 和 `make install` 会先退出正在运行的 OCGoRelay，避免旧实例占用单实例锁或 8787 端口。替换安装版请用 `make install`。

构建产物位于 `dist/OCGoRelay-0.1.0-macos_arm64/OCGoRelay.app`。

`make build` 会优先使用本机钥匙串里的代码签名身份（可用 `SIGN_IDENTITY="..."` 覆盖），这样每次重打包的签名身份保持不变，macOS 钥匙串不会每次启动都要求输入登录密码；没有可用身份时回退到 ad-hoc 签名，并把 designated requirement 固定为 bundle id。首次从旧的 ad-hoc 构建切换到新签名时，钥匙串可能再询问一次，选择「始终允许」即可。

## 首次使用

1. 点击菜单栏的 OCGo Relay 图标。
2. 选择「添加 OpenCode Go 密钥…」，粘贴在 OpenCode Console → API keys 创建的个人密钥（以 `oc_sk_` 开头）。
3. 点击「验证并保存」。验证通过后代理会自动启动。
4. 之后可以在面板顶部开关代理；勾选「登录时启动」随系统登录自动运行。

在「OpenCode Go 密钥…」里可以继续添加多个密钥、选择哪些密钥参与路由、移除已有密钥（至少保留一个参与路由）。选中的密钥参与路由；同一次会话（包括子代理）固定使用同一个 Key，新会话优先使用 5 小时剩余额度最高的 Key（同分依次比较周、月剩余额度，再相同则轮询）；绑定的 Key 限流或取消选中时会重新选择。绑定关系和选中状态会保存在本机，重启后保持。未选中的密钥保留在钥匙串中，但不参与路由。

每个 Key 的额度来自 OpenCode Go 的 `GET /v1/usage`（5 小时 / 周 / 月三个窗口），每 60 秒自动刷新，也可在首页或密钥页手动刷新。额度读取失败时保留上次结果并标记为已过期，超过 5 分钟未更新视为未知，排在已知额度之后；所有已选 Key 的 5 小时额度都用完时，网关返回 429。

密钥保存在 macOS 钥匙串中，不会写入日志；选中状态保存在本机 `Application Support` 的 `selection.json`，钥匙串里的密钥沿用旧的数组格式以兼容旧版。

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

### Pi

在 `~/.pi/agent/models.json` 中把内置 `opencode-go` provider 指向本地网关（保留 Pi 原有的模型和认证配置）：

```json
{
  "$schema": "https://pi.dev/schemas/models.schema.json",
  "providers": {
    "opencode-go": {
      "baseUrl": "http://127.0.0.1:8787"
    }
  }
}
```

之后照常运行 `pi` 并选择 `opencode-go/...` 模型即可。主会话和 pi-kit 子代理会固定使用同一个 Key；不同新会话会优先分配到 5 小时剩余额度最高的 Key。Pi 的 `auth.json` 可以保持原样，本地网关会用自己保存的 Key 覆盖上游认证。

## 托盘菜单

- 左侧点击图标：打开控制面板，可启停代理、复制本地端点、管理密钥、设置登录时启动、打开日志或退出。首页会显示参与路由的 Key 余额（5 小时剩余为主，周 / 月为辅），前两个展开显示，其余折叠为紧凑行，点击可进入密钥页查看全部。
- 首页会显示最近请求的提示词缓存变化：最新缓存命中率、较上次变化、缓存读取 / 输入 tokens 和最近 8 次趋势；换 Key 或缓存重建时会标注。
- 右侧点击图标：原生菜单，提供启动/停止代理、复制本地端点、设置密钥、登录时启动、打开日志和退出。

## 会话绑定

- 路由绑定键优先使用 `x-ocgo-session`，其次 `x-opencode-session`，再次 `session-id` / `x-session-id` / `x-session-affinity`，最后才从请求内容推导稳定的会话 ID。
- 新会话按 5 小时剩余额度从高到低选择当前选中的密钥；同分依次比较周、月剩余额度，仍相同按 round robin 轮流分配（按账号 ID 排序）；未选中的密钥、5 小时已限流或剩余 0% 的密钥不参与选路。
- 已有绑定的会话沿用绑定 Key 以保留提示词缓存；绑定 Key 被限流、剩余 0% 或取消选中时重新按额度选路。
- 已绑定的会话始终使用同一个 Key；即使遇到限流或错误也不会自动切换到其它 Key。
- 如果绑定的 Key 被移除或取消选中，该会话下次请求时才会重新分配。
- 长期不活跃的会话绑定会自动清理，再次出现时会重新分配 Key。
- pi-clients 使用 pi-kit subagent 扩展时，子代理请求会携带根会话的 `x-ocgo-session`，因此和主会话固定到同一个 Key。
- 客户端自带的 `x-opencode-session` 会原样转发给 OpenCode Go；缺少时会补齐稳定的会话 ID，供上游做路由与提示词缓存。

## 隐私

- 日志只记录请求时间、方法、路径、状态码、耗时和命中的 Key 后缀，不保存提示词或响应正文。
- 提示词缓存统计只保存 token 数量与 Key 标识，不保存提示词或响应正文。
- 应用只监听 `127.0.0.1`；不要把本地端点暴露到公网或分享给第三方。多 Key 仅用于自己合法持有的密钥，OpenCode 的服务条款不允许转售、共享凭据或用多账号绕过额度限制。

## 当前范围

只包含托盘控制、多 Key 额度展示与额度优先会话绑定和反向代理；不包含模型路由或远程访问。
