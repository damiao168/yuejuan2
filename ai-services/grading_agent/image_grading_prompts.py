"""图像阅卷按冻结版本读取提示词，启动时拒绝缺失或摘要不一致的文件。"""

import hashlib
import json
from pathlib import Path

PROBE_PROMPT = "visual-transport-probe-v3-20261021"
OBSERVE_PROMPT = "student-observation-v3-20261022-r4"
COMPARE_PROMPT = "frozen-rubric-comparison-v3-20261021"
COMPARE_PREFIX_PROMPT = "frozen-rubric-comparison-v3-20261106-prefix-v1"
OBSERVATION_TASKS = ("choice_observation", "fill_observation", "group_mapping", "steps_observation")


class ImageGradingPrompts:
    def __init__(self, root):
        root = Path(root)
        manifest = json.loads((root / "manifest.json").read_text(encoding="utf-8"))
        checksums = manifest.get("image_v3_files")
        files = {
            "probe": f"image-v3/{PROBE_PROMPT}/system.md",
            "observation": f"image-v3/{OBSERVE_PROMPT}/system.md",
            **{task: f"image-v3/{OBSERVE_PROMPT}/{task}.md" for task in OBSERVATION_TASKS},
            COMPARE_PROMPT: f"image-v3/{COMPARE_PROMPT}/system.md",
            COMPARE_PREFIX_PROMPT: f"image-v3/{COMPARE_PREFIX_PROMPT}/suffix.md",
        }
        if not isinstance(checksums, dict) or checksums.keys() != set(files.values()):
            raise ValueError("image v3 prompt manifest file set is invalid")
        prompts = {}
        for key, name in files.items():
            raw = (root / name).read_bytes()
            if hashlib.sha256(raw).hexdigest() != checksums[name]:
                raise ValueError(f"image v3 prompt checksum mismatch: {name}")
            # Markdown 保留一个文件末尾换行。只移除该换行，保持发给模型的空白和缓存前缀。
            prompts[key] = raw.decode("utf-8").removesuffix("\n")
        self.probe = prompts["probe"]
        self.observation = {task: f"{prompts['observation']}\n{prompts[task]}" for task in OBSERVATION_TASKS}
        self.comparison = {
            COMPARE_PROMPT: prompts[COMPARE_PROMPT],
            COMPARE_PREFIX_PROMPT: f"{prompts[COMPARE_PROMPT]}\n{prompts[COMPARE_PREFIX_PROMPT]}",
        }
