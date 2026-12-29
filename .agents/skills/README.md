# `.agents/skills/` — 意图 → Skill 分诊

本仓库采用**双层技能体系**，避免重复搬运上游协议语义，确保项目增量规则与 MaaFramework 6.0 官方规范严格对齐。

- **上位事实路由层（协议查证底座）**：[`maallmwiki`](maallmwiki/SKILL.md)（来自 `Windsland52/MaaLLMWiki`），负责把一切 MaaFramework 字段语义、默认值、PI V2.x 协议细节、Native/Binding API 签名与版本支持路由到版本锁定的上游权威出处，禁止凭记忆猜字段。
- **上位通用协议层（必读基座）**：直接来自上游的 `maafw-*` 四个技能文件，保持原样不改写，承载 MaaFramework 通用协议语义、接口结构、Custom 开发规范与在线调试验收方法。
- **下位《白银之城》项目增量层（叠加读取）**：`pipeline-guide` 与 `go-agent-guide`，仅记录 `MaaSilverPalace` 仓库特有的节点清单、安全红线、架构约束、按键布局与验收命令。

## 意图 → Skill 分诊表

| 开发 / 调试意图                                                                      | 上位通用协议层（必读）                        | 下位项目增量层（叠加读取）                        | 典型涉及路径                                                              |
| :----------------------------------------------------------------------------------- | :-------------------------------------------- | :------------------------------------------------ | :------------------------------------------------------------------------ |
| 核查任何 MaaFW / PI V2 / Binding 字段名、默认值、版本支持与协议行为                  | [`maallmwiki`](maallmwiki/SKILL.md)           | —                                                 | `.cache/maallmwiki/`、`.cache/maafw-docs/`、上游 pinned 出处              |
| 编写、修改或审查 Pipeline JSON（识别、动作、`next`、`wait_freezes`、锚点、覆盖层）   | [`maafw-pipeline`](maafw-pipeline/SKILL.md)   | [`pipeline-guide`](pipeline-guide/SKILL.md)       | `assets/resource/**/pipeline/**/*.json`                                   |
| 编写或调整 `interface.json`、任务定义、选项、预设、控制器与资源包入口                | [`maafw-interface`](maafw-interface/SKILL.md) | —                                                 | `assets/interface.json`、`assets/tasks/**/*.json`、`assets/locales/**`    |
| 编写或修改 Go Custom 识别/动作、视觉/3C 原语、`host` 注册或 C++20 `sp_native` 推理核 | [`maafw-custom`](maafw-custom/SKILL.md)       | [`go-agent-guide`](go-agent-guide/SKILL.md)       | `internal/**`、`native/sp_native/**`、`tools/schema/custom.*.schema.json` |
| 在线调试、识别未命中、点击不落点、ROI 校准、卡死定位、端到端验收                     | [`maafw-debug`](maafw-debug/SKILL.md)         | 按定位层交接 `pipeline-guide` 或 `go-agent-guide` | MSE / MaaDebugger、`PI_USER_DATA_DIR/debug/`                              |

## 阅读顺序

1. 先按上表加载对应的 **上位通用协议层** Skill，对齐 MaaFramework 6.0 协议语义与硬护栏。
2. 涉及 Pipeline 或 Go/C++20 业务代码时，再叠加读取对应的 **下位项目增量层** Skill。
3. 工程总入口与不可妥协的仓库级约束见 [AGENTS.md](../../AGENTS.md)，完整文档索引见 [docs/README.md](../../docs/README.md)。
