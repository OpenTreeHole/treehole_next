# 楼层搜索 V2

在已有认证下调用 `POST /api/v2/floors/search`，正文为 JSON。沿用搜索开关和用户分区、标签过滤。示例

```json
{
  "search": "\"旦大\" -江湾 OR “北区食堂”",
  "mode": "advanced",
  "scope": "main",
  "from": "2026-12-01",
  "before": "2026-12-12",
  "time_field": "created_at",
  "size": 10
}
```

- 默认 advanced。空格表示同时满足，英文双引号或中文双引号表示连续子串。减号紧跟字面排除词或短语，大写 OR 和单独的 | 分组。先做组内与及排除，再将各组取并集。上例的排除词只作用于第一组。每组必须有正向词。最多 8 个条件，每个最多 64 个字符，整串最多 256 个字符。
- exact 搜整个连续子串，符号、空格、百分号和下划线都按字面匹配。索引对字母做 lowercase，不保证与特定 MySQL 排序规则完全等价。normal 对全文执行 IK match，advanced 中每个未加引号的普通词使用 IK 并要求其所有分词都匹配。
- scope 可选 all、main、reply。时间字段可选 created_at、updated_at。日期按北京时间，起日包含，止日不包含。高级模式的 is:hole、is:reply、after:YYYY-MM-DD、before:YYYY-MM-DD 作用于整个搜索。冲突会返回 400。
- 返回 `{"items":[],"next_cursor":""}`。items 是经过权限和内容复核的楼层，省略被引用楼层的正文。按创建时间和 ID 倒序，size 默认 10，上限 50。下一页在原请求中加 cursor，值取自 next_cursor。过滤可能产生短页或空页，仅空游标表示结束。游标绑定用户、参数和服务实例，15 分钟内有效，重启或失效后从第一页重新查询。当前使用单实例，不持有 PIT，翻页期间插入的新帖需刷新，编辑或隐藏可能改变后续结果。
- 旧 GET/POST /api/floors/search 保持数组格式。只有同时配置 ES_V2_URL 和 ES_V2_LEGACY_EXACT=true 时，accurate=true 走新索引。其 start_time、end_time 仍按更新时间、Unix 秒和闭区间，按更新时间及 ID 倒序，offset 加 size 不超过 10000。普通搜索仍用原 ES。

## 同步与回退

新 ES 独立部署在受限内网，先安装匹配版本的 IK 和业务词典。ES_V2_URL 指向新集群根地址，旧 ELASTICSEARCH_URL 保持不变。不要让两个集群共用数据卷。新集群仅允许同步器和后端连接。

单实例运行 `go run ./cmd/floor-sync -state /state/sync.json`，用持久化目录保存进度。配置与写入端时区一致、启用 parseTime 的 MySQL DB_URL，数据库只需查询 floor 和 hole。同步器在新集群创建 floors_v2，目标已存在但没有进度文件时拒绝启动。不要将其他集群的进度文件与本索引混用。-once 只执行一轮，持续同步时不要传该参数。

按 ID 范围分批，写入文档 ID 为楼层 ID，检查 Bulk 每项结果。中断后用同一进度文件重启。首次 Loaded=true 且完成 refresh、核对数量与抽样后再启用后端。后续按更新时间增量轮询，重叠 30 秒，并逐段比对全表以修复硬删除或不改更新时间的状态变化。按 710 万 ID、每秒约 500 个计算，一轮至少约 4 小时。隐藏和删除在返回前通过 MySQL 复核，恢复可见的旧帖可能要等下一轮。监控同步器退出、Since 水位、ES 健康与磁盘。

只需回退旧精准入口时关闭 ES_V2_LEGACY_EXACT。整体回退时重新部署原后端镜像和配置。旧 ES 仍由旧写入路径维护，不对新卷做版本降级。数据库没有新增表、触发器或字段。
