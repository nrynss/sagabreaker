-- Provider reconciliation metadata only. No text, response bodies or credentials.
ALTER TABLE inference_charges ADD COLUMN request_id TEXT NOT NULL DEFAULT '';
ALTER TABLE inference_charges ADD COLUMN response_id TEXT NOT NULL DEFAULT '';
ALTER TABLE inference_charges ADD COLUMN http_status INTEGER NOT NULL DEFAULT 0;
