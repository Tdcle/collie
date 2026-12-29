# GitHub 与项目分支 API

所有路径都在 Hub 上。沿用所有者浏览器会话或主令牌，机器凭据没有权限。写请求用 JSON，成功为 HTTP 200。下文以 `P = /api/projects/{id}` 表示一个已登记的项目。既有 `#/hooks` 和 Webhook 凭据与这些接口互相独立。

## Hub 凭据

| 方法与路径 | 请求 |
| --- | --- |
| `GET /api/github/status` | 无。只读本地状态 |
| `PUT /api/github/token` | `{"token":"<PAT>"}`。验证通过才替换 |
| `POST /api/github/test` | 无。验证已保存的 PAT |
| `DELETE /api/github/token` | 无。移除凭据并清空缓存 |

四个接口返回相同的字段，业务失败也用此格式。

```json
{"configured":true,"masked":"********","login":"alice","tested_at":"2026-12-29T02:00:00Z","ok":true,"error_code":""}
```

未配置时 `masked` 为空。验证信息仅在进程内保存，重启后 `configured` 仍反映文件状态，`tested_at` 为空表示尚未验证。PUT 失败时 `ok=false`，原凭据保留。未配置也可匿名访问公开仓库。

## 主对话项目胶囊

`POST /api/super/say` 仍接收扁平 JSON。`text` 必填，建议每条消息带一个新的 32 位十六进制 `client_id`，网络重试原样重发。四种请求示例如下。

| 选择 | 请求 |
| --- | --- |
| 自动 | `{"text":"解释这段代码"}` |
| 已登记项目 | `{"text":"检查测试","project_id":"prj_123","branch":"main","kind":"codex","model":"gpt-5.4","effort":"high","file_machine":"hub"}` |
| 临时目录 | `{"text":"检查测试","machine":"win","cwd":"C:\\work\\book","branch":"topic"}` |
| 仅远端仓库 | `{"text":"分析仓库","github_repo":"owner/repo","branch":"main"}` |

正文明确指定的目标优先，其次是胶囊选择的项目、目录或仓库，再应用兼容的单次 `kind`、`model`、`effort`，最后自动派活。无胶囊时原有单次机器选择仍可使用。`file_machine` 只标记附件所在机器。用户消息保留原文，路由提示只进入触发器。

- 选择项目时只需传 `project_id`。Hub 从登记记录取机器、目录和 GitHub 绑定。如果同时传 `machine`、`cwd` 或 `github_repo`，须与记录一致。路径按目标机器规范化，仓库名忽略大小写。
- 临时目录和下文 `/api/git/inspect` 都要求显式在线机器 ID，Hub 传 `"hub"`，不可传空串、`"auto"` 或机器显示名。目录用目标机器的绝对路径或 `~`、`~/work`，不接受控制字符。临时目录不自动登记。
- 仅远端仓库传 `owner/repo`，不附带机器或目录。Hub 提示暂无本地工作区，不自动选择同名项目、克隆或绑定。已有绑定时可从仓库列表选择对应的 `project_id`。
- `branch` 为可选字段，可随已登记项目、临时本地 Git 目录或仅远端仓库一并提交。Hub 校验其为合法 Git 分支名（不含空白、控制字符、`..`、`//`、`@{`、前导/尾随 `/`、尾随 `.`、`.lock` 段或保留名），并在触发器上下文透传 `branch=<name>`；未选择项目、目录或仓库时不可单独传 `branch`。空值省略以兼容历史 `client_id` 摘要，非空时参与幂等冲突（409）判定。

成功返回 `{"entry":"e123","trigger":"t124"}`。同一请求优先返回已有回执，即使项目后来被删除或目标离线。相同 `client_id` 改变请求内容返回 409。未知项目、选择冲突、目录无效或机器离线返回 400，不会切到其他机器。核对或保存失败返回 503。错误格式为 `{"error":"说明"}`。

## 登记本地目录

`POST /api/projects` 接受 `{"machine":"hub","cwd":"~/book","name":"Book","kind":"codex","model":"gpt-5.4","effort":"high","create_only":true}`。仅 `cwd` 必填。`create_only` 默认为 `false`，沿用同机器同规范化路径覆盖更新的行为。传 `true` 时在项目锁内检查，命中直接返回原项目，保留名称、路径、Agent、模型、思考强度、绑定和时间戳。未命中时创建项目。

成功返回 `{"ok":true,"project":{"id":"prj_123","name":"Book","machine":"","cwd":"~/book","kind":"codex","model":"gpt-5.4","effort":"high","created_at":"2026-12-29T02:00:00Z","updated_at":"2026-12-29T02:00:00Z"}}`。`project` 与 `GET /api/projects` 中对象相同，Hub 的 `machine` 在项目记录中为空串。参数错误为 400 `{"error":"说明"}`，保存失败为 503 `{"error":"项目保存失败，请重试","error_code":"storage_error"}`。

## 可访问仓库

`GET /api/github/repos?page=1&per_page=30` 需要 Hub 已配置 PAT。`page` 从 1 开始，默认 1，`per_page` 为 1–50，默认 30。参数越界返回 400 `invalid_request`，未配置返回 400 `token_required`。

```json
{
  "items": [{
    "id": 42, "full_name": "owner/repo", "private": true,
    "default_branch": "main", "pushed_at": "2026-12-28T08:30:00Z",
    "description": "Example", "project_ids": ["prj_123", "prj_456"]
  }],
  "page": 1, "per_page": 30, "has_next": true
}
```

Hub 按最近推送时间降序读取一页 `/user/repos`，只根据 `Link` 的 `rel="next"` 返回 `has_next`。不自动翻页。浏览器响应使用 `Cache-Control: no-store`。Hub 按 PAT 隔离上游原始响应缓存，60 秒后用 ETag 重新验证，沿用限流退避。不会返回 PAT 或 clone URL。缺失的描述或推送时间为空串，描述按 UTF-8 截至 512 字节后加省略标记。展示时按不可信文本处理。

每次响应都按当前项目快照计算 `project_ids`。仓库 ID 和名称同时匹配的项目在前，仅存仓库名的旧项目在后，名称比较忽略大小写。同名不同 ID 不匹配。无匹配返回 `[]`，多台机器的匹配全部保留，供用户选择。若同 ID 的绑定名称已过期，该项目不会列入匹配，响应头 `X-Collie-Repo-Renamed` 列出相关的十进制仓库 ID，多个用逗号分隔。可按 `github_repo_id` 找到旧项目，提示用户用下文的 `refresh` 刷新绑定。

### 仓库分支列表

`GET /api/github/repos/{owner}/{repo}/branches?page=1&per_page=30` 沿用所有者鉴权并需要 Hub 已配置 PAT，响应带 `Cache-Control: no-store`。

- `owner/repo` 不合法返回 400 `invalid_repo`；`page`（默认 1，≥1）或 `per_page`（默认 30，1–50）越界返回 400 `invalid_request`；未配置 PAT 返回 400 `token_required`。
- 成功裁剪上游字段，仅返回：

```json
{"items":[{"name":"main","protected":true}],"page":1,"per_page":30,"has_next":false}
```

Hub 复用 `/user/repos` 同款的 PAT 隔离 60 秒上游缓存、ETag/304 重新验证与 429 限流退避；上游返回非法分支名或越界页长返回 502 `github_response`。

## 项目绑定

`POST P/github/bind` 接受以下请求之一。

| 操作 | 请求 |
| --- | --- |
| 手动绑定 | `{"action":"bind","repo":"owner/repo"}` |
| 从本地 Git 配置绑定 | `{"action":"bind","remote":"origin"}`。省略 `action` 默认为 `bind`，省略 `remote` 默认为 `origin`。`remote` 与 `repo` 互斥 |
| 根据原仓库的数字 ID 刷新名称 | `{"action":"refresh"}` |
| 解绑 | `{"action":"unbind"}` |

成功返回 `{"ok":true,"project":{...}}`。项目沿用 `GET /api/projects` 的对象，增加 `github_repo` 字符串、`github_repo_id` 整数和 `github_remote` 字符串，空值省略。手动绑定没有 remote。更换到不同 ID 的仓库须先解绑。修改项目机器或目录会清除绑定。

## PR 和 Issue

| 方法与路径 | 返回 |
| --- | --- |
| `GET P/github/pulls`、`GET P/github/issues` | `{"items":[Item],"page":1,"per_page":20,"has_next":true}` |
| `GET P/github/pulls/{number}`、`GET P/github/issues/{number}` | `{"item":Item,"comments":[Comment],"comments_has_next":false,"comments_error_code":"","ci":CI}`。仅 PR 详情含 `ci` |

列表查询参数 `state=open|closed|all`，默认 `open`，已合并的 PR 包含在 `closed` 中。`page` 从 1 开始，`per_page` 为 1–50，默认 20。Issue 在当前 GitHub 页内剔除 PR，即使 `items` 为空也须按 `has_next` 翻页。列表缓存 60 秒，详情和评论 30 秒，CI 20 秒。

Item 如下。`state` 为 `open`、`closed` 或 `merged`，`merged_at` 为空表示未合并。Issue 的 `head` 和 `base` 内为空字符串。`body` 仅在详情非空时出现。

```json
{
  "number": 7, "title": "Fix example", "state": "merged", "draft": false,
  "merged_at": "2026-12-28T08:30:00Z", "updated_at": "2026-12-28T08:30:00Z",
  "html_url": "https://github.com/owner/repo/pull/7",
  "body": "Description", "user": {"login": "alice"},
  "head": {"ref": "topic", "sha": "0123456789abcdef0123456789abcdef01234567"},
  "base": {"ref": "main", "sha": "abcdef0123456789abcdef0123456789abcdef01"},
  "comments": 1
}
```

Comment 为 `{"user":{"login":"alice"},"body":"Text","created_at":"2026-12-28T08:00:00Z"}`。只取首批 10 条讨论评论，更多评论可打开 `html_url`。标题、正文、单条评论按 UTF-8 分别截取至 512、8192、2048 字节后加省略标记。展示时按不可信文本处理。评论加载失败仍返回详情，见 `comments_error_code`。

CI 示例

```json
{"state":"unknown","sources":{"statuses":"success","actions":"success","checks":"unknown"},"errors":{"checks":"github_forbidden"}}
```

来源值有 `failure`、`unknown`、`pending`、`success`、`none`。汇总按此前四项的顺序取最高优先级。无有效结果时返回 `unknown`。来源权限不足或结果不完整时不会显示全绿。没有有效 head SHA 时 `sources` 为空，`errors.head` 为 `github_response`。

## Git 分支

`POST /api/git/inspect` 接收 `{"machine":"hub","cwd":"~/book"}`，无需登记项目或配置 PAT。返回下方相同的工作区状态，响应带 `Cache-Control: no-store`。Hub 复用目标端的只读检查和秘密目录保护，不创建项目。

- 400 `not_git_repo` 表示未识别为 Git 工作区，409 `node_upgrade_required` 表示节点暂不支持检查。两者都可保留普通目录选择，隐藏 Git 功能。
- 400 `invalid_request` 表示机器 ID、路径格式或目录访问校验失败。503 `machine_offline` 表示机器离线或连接不可用。

| 方法与路径 | 请求 |
| --- | --- |
| `GET P/git` | 无 |
| `POST P/git/switch` | `{"name":"main","expected_head":"<完整 SHA>"}` |
| `POST P/git/create` | `{"name":"topic","expected_head":"<完整 SHA>"}`。从预期 HEAD 新建并切换 |

三者均返回操作后的工作区状态。

```json
{"head":"0123456789abcdef0123456789abcdef01234567","branch":"main","branches":["main","topic"],"dirty":false,"remotes":{"origin":"owner/repo"}}
```

`branch` 为空表示分离 HEAD。无提交时 `head` 为空，不能切换或创建。`branches` 仅含本地分支，`remotes` 仅含能解析为 GitHub 仓库的远端名称与仓库名。`dirty=true` 时应禁用写操作。操作期间目标机器暂停新助手派发，已在其他工作区运行的助手不受影响。节点离线不排队。若操作中断线，重连后先刷新状态。

## 派给主脑

`POST P/github/dispatch` 接受 `{"kind":"issue","number":7,"client_id":"1234567890abcdef1234567890abcdef"}`。`kind` 为 `issue` 或 `pull`，`number` 是正整数。每次新操作生成 16 字节随机数，编码为 32 位十六进制字符串。网络重试复用原 `client_id`。不传标题、正文、角色、工作目录或机器。

成功返回 `{"entry":"e123","trigger":"t124"}`，表示主脑已收件。相同请求重试返回原回执。主脑使用 `github:owner/repo#7` 检查重复派活，实际助手分配由主脑决定。不会关闭已有决策卡片。

## 错误处理

除凭据、主对话和项目登记接口外，业务错误为 `{"error_code":"..."}`。通用鉴权层另用 HTTP 401 或 403 与 `{"error":"..."}`。

| HTTP | error_code |
| --- | --- |
| 400 | `invalid_request`、`invalid_branch`、`invalid_repo`、`invalid_token`、`token_required`、`not_git_repo` |
| 403 | `github_forbidden` |
| 404 | `project_not_found`、`remote_not_found`、`github_not_found`、`branch_not_found` |
| 409 | `repo_id_mismatch`、`repo_unbound`、`repo_renamed`、`project_changed`、`workspace_busy`、`head_changed`、`dirty_worktree`、`node_upgrade_required`、`branch_exists`、`client_id_conflict` |
| 429 | `rate_limited`。Hub 在 GitHub 指定时间前暂停上游请求 |
| 502 | `proxy_error`、`github_unreachable`、`github_response`、`git_failed` |
| 503 | `machine_offline`、`secret_unavailable`、`storage_error` |

遇到 `head_changed` 重新检查 HEAD，`repo_renamed` 用 refresh 校验 ID，`node_upgrade_required` 提示升级节点。`workspace_busy` 包含只读助手、派活或分支操作占用。不要自动重试写操作。