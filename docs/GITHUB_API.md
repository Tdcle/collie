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

除凭据接口外，业务错误为 `{"error_code":"..."}`。通用鉴权层另用 HTTP 401 或 403 与 `{"error":"..."}`。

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