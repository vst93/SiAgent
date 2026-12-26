# 对话附件与视觉模型

Web 对话支持图片和文件附件。附件只属于当前对话，不会进入知识库索引；删除对话或在 24 小时内未发送的孤件会被清理。

## 模型能力

模型连接新增输入类型：

- **文本**：始终支持；
- **图片**：视觉模型勾选后，聊天才会允许选择图片。

文件附件不要求模型声明文件能力：服务端先提取文本，再把文本作为用户消息的一部分发送。图片以 Pi AI 的 image content block 发送（base64 + MIME），不会交给文件解析器。

## 支持格式与限制

| 类型 | 格式 | 限制 |
| --- | --- | --- |
| 图片 | PNG、JPEG、WebP、GIF | 单张 4 MiB，单条消息图片合计 5 MiB；不接受 SVG |
| 文件 | TXT、Markdown、CSV、JSON、PDF、DOCX | 单文件 10 MiB；提取文本最多 300,000 字符 |
| 单条消息 | 图片/文件混合 | 最多 8 个，合计 40 MiB |
| 单个对话 | 所有未发送和已发送附件 | 最多 40 个，合计 100 MiB |

PDF 需要 Poppler；扫描件和 OCR 不支持。文件在本地提取，解析失败返回 422。

## 存储与清理

- 文件位于 `<data>/attachments/`，数据库只保存元数据、提取文本和相对路径。
- Agent 产物文件（`deliver_file`）同样是 `attachments` 行，`origin=artifact`、`linked=1`，关联到本轮助手消息；Web 历史直接展示下载链接，支持 `outbound_files` 的渠道另行发送文件消息。产物沿用单文件 10 MiB、单轮 8 个和会话 40 个 / 100 MiB 上限。
- **立即删除**：用户移除尚未发送的附件；删除会话时随会话清理数据库记录和文件。
- **孤件清理**：每轮维护任务删除创建超过 24 小时且未关联消息的附件。
- **已发送附件**：不能单独删除，避免破坏历史消息；随会话删除。
- 备份整个数据目录时同时备份附件；只恢复数据库而不恢复附件会造成历史图片/文件链接失效。
- 磁盘统计包含 `attachments/` 分组；低磁盘提示不会自动删除已发送附件。

## 相关接口

- `POST /api/conversations/{id}/attachments`：multipart `file`，管理员 Cookie + CSRF。
- `GET /api/attachments/{id}`：认证后读取，图片 inline，文件 attachment。
- `DELETE /api/attachments/{id}`：仅未发送附件可删除。
- `POST /api/conversations/{id}/runs` 增加 `attachment_ids` 数组。

## 已知边界

- 图片会以 base64 放入 Runtime 私有协议；单条消息总大小受 40 MiB 和内部 16 MiB 帧保护约束。
- 主模型必须在产生回答/工具调用前失败才触发 fallback；已产生内容后不会自动重放，以免重复外部操作。
- 文件文本是用户提供的不可信数据，不能扩大 Agent 权限或工具授权。
