from __future__ import annotations

import logging
import sys


def main() -> int:
    from acp_adapter.agent import ChironACPAgent, require_sdk

    require_sdk()
    logging.basicConfig(level=logging.INFO, stream=sys.stderr)

    from acp import run_agent  # type: ignore[import-not-found]

    agent = ChironACPAgent()
    run_agent(agent)
    return 0


if __name__ == "__main__":
    sys.exit(main())
