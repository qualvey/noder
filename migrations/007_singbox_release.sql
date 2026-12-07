-- sing-box 内核制品库（与 distfile 独立，模板仍走 template 单一来源）。
-- 首版仅 windows/amd64，stable/beta 双通道，公开匿名下载 + sha256 校验。

CREATE TABLE IF NOT EXISTS singbox_release (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    version VARCHAR NOT NULL,
    arch VARCHAR NOT NULL DEFAULT 'amd64',
    platform VARCHAR NOT NULL DEFAULT 'windows',
    channel VARCHAR NOT NULL DEFAULT 'stable',
    stored_name VARCHAR NOT NULL,
    sha256 VARCHAR NOT NULL,
    size BIGINT NOT NULL DEFAULT 0,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    remark VARCHAR,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE UNIQUE INDEX IF NOT EXISTS singbox_release_version_idx
    ON singbox_release (version, arch, platform, channel);
