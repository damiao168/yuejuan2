# Lab 评测入口

| 任务 | 运行说明 |
| --- | --- |
| 主观题评分、分组和转人工 | [离线主观题评测](subjective/README.md) |
| 答题卡区域、提示词登记和固定响应 | [答题卡区域评测](template_analysis/README.md) · [提示词与回放](template_analysis/README.template-analysis-v7.md) |
| 数学识别过程 | [数学识别评测](math-recognition/README.md) |
| Lab 合成评分、治理和发布门禁 | [Lab 命令](../README.md) |

运行合成评测时将新报告写入 `output/`。静态样例用于复核指标格式和预期分支，真实质量评测需提供经授权的脱敏数据和指定的模型与提示词版本。

福建数学仿真中的 PDF 使用 Git LFS。运行该数据集的生成或导入工具前，从仓库根目录执行以下命令。其他资料例如 PNG 和 JSON 仍随普通检出获取。

```sh
git lfs pull --include="lab/evals/**/*.pdf"
```

[福建数学仿真数据集](synthetic/fujian-2024-junior-math-v1/README.md)
