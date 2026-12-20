from __future__ import annotations

import os

from .health import DEFAULT_MAX_AGE, check_health


def main() -> None:
    path = os.getenv("EDUGRADE_WORKER_HEALTH_FILE", "")
    max_age = os.getenv("EDUGRADE_WORKER_HEALTH_MAX_AGE", DEFAULT_MAX_AGE)
    raise SystemExit(0 if check_health(path, max_age) else 1)


if __name__ == "__main__":
    main()
