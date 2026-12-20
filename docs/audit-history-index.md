# 审计记录与仓库产物

## 历史记录入口

| 记录 | 内容 |
| --- | --- |
| [2026-10-04 前端改进修复](https://github.com/damiao168/yuejuan2/blob/8aa4c5c124db754bbc2ef1ef5708ca15fd75f35a/frontend-review-report/%E5%89%8D%E7%AB%AF%E6%94%B9%E8%BF%9B%E4%BF%AE%E5%A4%8D%E8%AE%B0%E5%BD%95-2026-10-04.md) | 前端审阅后的实现记录，相关 HTML 报告和截图位于同目录。 |
| [2026-10-10 平台扫描](https://github.com/damiao168/yuejuan2/blob/8aa4c5c124db754bbc2ef1ef5708ca15fd75f35a/reports/platform-audit-2026-10-10/README.md) | 本地 SonarQube、Semgrep、CodeQL、工作流和覆盖率检查，含各扫描范围与结果入口。 |
| [2026-10-11 CodeQL Go 整改](https://github.com/damiao168/yuejuan2/blob/8aa4c5c124db754bbc2ef1ef5708ca15fd75f35a/reports/codeql-remediation-2026-10-11/go-remediation.md) | Go 整改记录，含模型端点公网地址的特殊用途网段依据。 |
| [2026-10-11 SonarQube 复扫](https://github.com/damiao168/yuejuan2/blob/8aa4c5c124db754bbc2ef1ef5708ca15fd75f35a/reports/sonar-remediation-2026-10-11/final-remediation-report.md) | 原始 2,223 项和复扫新增 47 项的处置情况，以及覆盖率与质量门禁的验收边界。 |
| [2026-10-27 产品体验审计](https://github.com/damiao168/yuejuan2/blob/8aa4c5c124db754bbc2ef1ef5708ca15fd75f35a/reports/product-simplicity-audit-2026-10-27/README.md) | 共 120 项观察，另有 6 项待验证的功能或界面疑点。 |
| [2026-10-28 界面文案修订](https://github.com/damiao168/yuejuan2/blob/8aa4c5c124db754bbc2ef1ef5708ca15fd75f35a/reports/microcopy-fix-2026-10-28/README.md) | 108 项变更、1 项保留，以及逐项实施和验证记录。 |

上表固定在基线提交 `8aa4c5c124db`。有仓库访问权限的读者也可在本地用 `git show 8aa4c5c124db:路径` 查阅，文件路径以仓库根目录为起点。

## 本地历史附件

下列文件来自原维护工作区的本地报告目录，已逐份核对并复制到本地归档。文件仅向获得相应资料访问权限的维护者提供，验收状态以各设计、实施文档记载的范围为准。

| 原引用 | 本地归档内路径 |
| --- | --- |
| AI 输出截断实施 | `reports/ai-output-truncation-implementation-2026-10-18/implementation.md` |
| 阅卷题目上下文缓存对照 | `reports/grading-question-context-cache-design-2026-11-06.md` |
| 阅卷产品 A4 对照 | `reports/ai-marker-suite-comparison-2026-10-18.md` |
| 阅卷书签实施 | `reports/personal-review-bookmarks-implementation-2026-10-18/implementation-plan.md` |
| 混合答题卡部署 | `reports/answer-sheet-hybrid-deployment-20261016.json` |
| 本场 AI 试改验证 | `reports/scoring-trial-2026-10-19/verification.md` |
| 多模态答题卡部署 | `reports/answer-sheet-multimodal-deployment-20261016.json` |
| 多模态模型复测 | `reports/answer-sheet-model-verification-20261017.json` |
| DeepSeek 模板复测 | `reports/answer-sheet-deepseek-retry-20261017.json` |

## 报告大小检查

在仓库根目录运行 `node scripts/ci/check-repository-artifacts.mjs`。本地读取 Git 索引里的暂存对象，CI 读取检出版本的索引。单文件上限适用于以下路径中的普通文件。

- `reports/` 与 `frontend-review-report/` 下的文件。
- `lab/evals/` 下任意层级的 PDF 文件。

默认上限为 **1 MiB（1,048,576 字节）**。[历史上限](../scripts/ci/repository-artifact-limits.json)记录基线中 37 个超限路径各自已有的字节数。已有路径可在原上限内更新，复制或改名后的新路径使用默认上限。

日常扫描原始结果和截图放在 Git 忽略的 `output/` 目录。根目录 `reports/` 下新增的 JSON 和 SARIF 默认忽略，已有跟踪的证据仍可按历史位置查阅。需要版本化的证据可提交精简摘要，记录生成命令、版本、范围、退出状态和原始产物校验值。原本地 OCR 基准脚本已经退役，既有结果可按历史评估记录查阅。当前 OCR 使用学校启用的受管多模态 API。[历史 OCR 评估](evaluation/local-ocr-performance-2026-09-01.md) · [现行能力验证](verification-status.md)

## 归档前核对

表中使用基线提交 `8aa4c5c124db` 的 Git 文件对象大小，单位为未压缩字节。

| 范围 | 文件数 | 字节数 |
| --- | ---: | ---: |
| `reports/` | 1,122 | 143,562,072 |
| `frontend-review-report/` | 43 | 12,074,117 |
| `lab/evals/` 中的 PDF | 7 | 19,891,528 |

`reports/` 的 1,122 个路径对应 1,060 个不同的 Git 对象，重复路径合计 21,566,179 字节。这些数字衡量检出文件内容，克隆体积取决于 Git 历史和压缩结果。

- OCR 性能说明的基准摘要和运行环境已固定到历史提交。学校助手 API 文档指向当前部署配置和验收说明。[OCR 性能说明](evaluation/local-ocr-performance-2026-09-01.md) · [学校助手 API](api/school-assistant.md)
- Lab 集成检查读取 `lab/evals/reports/latest-report.json` 和 `graduation-audit.json`。主观题离线评测和答题卡区划回放均从 Lab 评测索引进入。[Lab 集成检查](../scripts/check-lab-integration.mjs) · [Lab 评测索引](../lab/evals/README.md)
- 福建数学仿真数据集的 PDF 由 Git LFS 按对象摘要管理，数据集清单继续引用原路径。使用生成脚本或导入工具前先下载该目录下的 LFS 对象。[数据集清单](../lab/evals/synthetic/fujian-2024-junior-math-v1/manifest.json) · [生成脚本](../scripts/generate-fujian-2024-math-simulation.py)

独立归档演练已逐份核对两个报告目录的 1,165 个 Git 文件。另有上表 9 个本地附件按原路径保存，逐份核对源文件和归档成员的 SHA-256。受控远端归档仍待完成。
