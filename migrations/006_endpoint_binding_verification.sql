-- Endpoint-Agent binding verification (intention -> verification)
-- Adds advertised/listen split and verification statuses.

ALTER TABLE node ADD COLUMN IF NOT EXISTS network_mode VARCHAR NOT NULL DEFAULT 'direct';
ALTER TABLE node ADD COLUMN IF NOT EXISTS advertised_address VARCHAR;
ALTER TABLE node ADD COLUMN IF NOT EXISTS advertised_port INTEGER;
ALTER TABLE node ADD COLUMN IF NOT EXISTS listen_address VARCHAR;
ALTER TABLE node ADD COLUMN IF NOT EXISTS listen_port INTEGER;
ALTER TABLE node ADD COLUMN IF NOT EXISTS verification_status VARCHAR NOT NULL DEFAULT 'verified';
ALTER TABLE node ADD COLUMN IF NOT EXISTS last_verified_at TIMESTAMPTZ;
UPDATE node SET network_mode='direct' WHERE network_mode IS NULL OR network_mode='';
UPDATE node SET verification_status='verified' WHERE verification_status IS NULL OR verification_status='';

ALTER TABLE endpoint_agent_bindings ADD COLUMN IF NOT EXISTS verification_status VARCHAR NOT NULL DEFAULT 'active';
ALTER TABLE endpoint_agent_bindings ADD COLUMN IF NOT EXISTS claim_token_hash VARCHAR;
ALTER TABLE endpoint_agent_bindings ADD COLUMN IF NOT EXISTS claim_token_expires_at TIMESTAMPTZ;
ALTER TABLE endpoint_agent_bindings ADD COLUMN IF NOT EXISTS verified_at TIMESTAMPTZ;
ALTER TABLE endpoint_agent_bindings ADD COLUMN IF NOT EXISTS verified_by VARCHAR;
ALTER TABLE endpoint_agent_bindings ADD COLUMN IF NOT EXISTS last_verify_error TEXT;
UPDATE endpoint_agent_bindings SET verification_status='active' WHERE verification_status IS NULL OR verification_status='';
