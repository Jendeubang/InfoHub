-- Migration 000145 down: drop the upload DLQ table.
DROP TABLE IF EXISTS upload_dlq;
