from __future__ import annotations

RUN_ACCESS_CLAUSE = """
   AND tenant_id = $2
   AND (user_id = $3 OR user_id IS NULL)
   AND root_session_id = $4
"""
