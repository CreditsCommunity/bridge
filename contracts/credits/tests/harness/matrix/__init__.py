"""The certificate matrix (plan Task 6): every (type, target) row with the checks it declares.

Rows live in rows_<contract>.py (Tasks 9-31), each exporting ROWS (a list of checks.Row) and
make_env(deploy, clock) -> an Env (see checks.py). test_cert_matrix.py runs every declared check and
reports every other check as skipped, never as passed (S12).
"""
