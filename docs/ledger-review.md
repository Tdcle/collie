# 验收与记忆恢复

`collie ledger pending [--project-id ID]` 按提交时间列出最新待验尝试，包含秒数、版本、标准、产物、独立复核 Worker 和下一步。未指派复核人时由操作者决定。以下命令中的版本号取自待验摘要。

```sh
collie ledger accept --attempt-id A --revision 12 --note "人工整体确认" T
collie ledger accept --attempt-id A --revision 12 --passed build=run42 --passed smoke=run43 T
collie ledger rework --attempt-id A --revision 12 --passed build=run42 --failed smoke=exit1 T
```

整体确认记录为 manual，不自动补齐逐项通过。提供全部证据记为 evidence，只有条目判定或部分证据记为 criteria。旧客户端可沿用已有参数。返工保留已通过项，并将未通过项、证据和原版本交给执行者。网络重试请复用相同的参数和请求号。

派单时用 `spawn --high-impact` 标识高影响任务。具有 deploy、production、release、publish、delete、destructive、high-impact 或 high_impact 权限标记的契约也要求授权。验收与返工均需所有者或当前获授权主脑提供 `--authorize-review --revision N --note 理由`。仅配对的机器不能自行授权。旧 Hub 缺少能力时，新 CLI 会阻止需要新版保障的操作。

使用 `collie project-memory proposals --project-id ID --status pending` 查看当前版本、冲突和逾期标记。7 天未处理标为逾期，旧记录按升级后首次观测计算最短年龄。冲突项可拒绝后基于新版本重提。approve 和 reject 均支持 `--project-id ID --proposal-id P --reason 理由`。

用 `collie project-memory show --project-id ID --archive` 查看 Dream 归档与源修订。用 `collie project-memory restore --project-id ID --rev-id 归档的rev_id --reason 理由` 恢复归档前的源文档。源版本或哈希变化会阻止覆盖。归档和恢复记录均保留。
