-- Migration 000140 down: drop the user-department relation table.
DROP TABLE IF EXISTS user_dept_map;
