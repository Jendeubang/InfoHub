-- Migration 000144 down: drop the document lifecycle table.
-- Safe: only extension metadata; upstream knowledges are untouched.
DROP TABLE IF EXISTS doc_lifecycle;
