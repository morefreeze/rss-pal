CREATE TABLE IF NOT EXISTS newsletter_issues (
    id SERIAL PRIMARY KEY,
    issue_number INT NOT NULL UNIQUE,
    slug VARCHAR(120) NOT NULL UNIQUE,
    title VARCHAR(300) NOT NULL,
    subtitle VARCHAR(500) NOT NULL DEFAULT '',
    editorial TEXT NOT NULL DEFAULT '',
    sections_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    period_start TIMESTAMPTZ NOT NULL,
    period_end TIMESTAMPTZ NOT NULL,
    status VARCHAR(32) NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'published', 'archived')),
    published_at TIMESTAMPTZ,
    created_by INT REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
ALTER TABLE newsletter_issues ENABLE ROW LEVEL SECURITY;
ALTER TABLE newsletter_issues FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS newsletter_issues_admin ON newsletter_issues;
CREATE POLICY newsletter_issues_admin ON newsletter_issues
    USING (app_rls_bypass()) WITH CHECK (app_rls_bypass());

CREATE TABLE IF NOT EXISTS newsletter_items (
    id SERIAL PRIMARY KEY,
    issue_id INT NOT NULL REFERENCES newsletter_issues(id) ON DELETE CASCADE,
    section_key VARCHAR(64) NOT NULL DEFAULT 'ai',
    sort_order INT NOT NULL DEFAULT 0,
    normalized_url VARCHAR(2048) NOT NULL,
    url VARCHAR(2048) NOT NULL,
    title VARCHAR(500) NOT NULL,
    source_name VARCHAR(255) NOT NULL DEFAULT '',
    author VARCHAR(255) NOT NULL DEFAULT '',
    published_at TIMESTAMPTZ,
    summary TEXT NOT NULL DEFAULT '',
    editor_comment TEXT NOT NULL DEFAULT '',
    tags TEXT[] NOT NULL DEFAULT '{}',
    ai_score INT NOT NULL DEFAULT 0,
    community_score DOUBLE PRECISION NOT NULL DEFAULT 0,
    like_count INT NOT NULL DEFAULT 0,
    save_count INT NOT NULL DEFAULT 0,
    reader_count INT NOT NULL DEFAULT 0,
    source_origin VARCHAR(32) NOT NULL DEFAULT 'rss',
    article_id INT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (issue_id, normalized_url)
);
ALTER TABLE newsletter_items ENABLE ROW LEVEL SECURITY;
ALTER TABLE newsletter_items FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS newsletter_items_admin ON newsletter_items;
CREATE POLICY newsletter_items_admin ON newsletter_items
    USING (app_rls_bypass()) WITH CHECK (app_rls_bypass());

CREATE TABLE IF NOT EXISTS newsletter_candidate_states (
    normalized_url VARCHAR(2048) PRIMARY KEY,
    url VARCHAR(2048) NOT NULL,
    title VARCHAR(500) NOT NULL DEFAULT '',
    source_name VARCHAR(255) NOT NULL DEFAULT '',
    status VARCHAR(32) NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'shortlisted', 'skipped', 'deferred', 'published')),
    ai_score INT,
    ai_dimensions JSONB,
    ai_section VARCHAR(64) NOT NULL DEFAULT '',
    ai_reason TEXT NOT NULL DEFAULT '',
    ai_summary TEXT NOT NULL DEFAULT '',
    ai_scored_at TIMESTAMPTZ,
    manual_note TEXT NOT NULL DEFAULT '',
    updated_by INT REFERENCES users(id) ON DELETE SET NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
ALTER TABLE newsletter_candidate_states ENABLE ROW LEVEL SECURITY;
ALTER TABLE newsletter_candidate_states FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS newsletter_candidate_states_admin ON newsletter_candidate_states;
CREATE POLICY newsletter_candidate_states_admin ON newsletter_candidate_states
    USING (app_rls_bypass()) WITH CHECK (app_rls_bypass());

CREATE TABLE IF NOT EXISTS newsletter_subscribers (
    id SERIAL PRIMARY KEY,
    email VARCHAR(320) NOT NULL,
    normalized_email VARCHAR(320) NOT NULL UNIQUE,
    status VARCHAR(32) NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'unsubscribed')),
    source VARCHAR(64) NOT NULL DEFAULT 'web',
    unsubscribe_token VARCHAR(64) NOT NULL UNIQUE,
    subscribed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    unsubscribed_at TIMESTAMPTZ
);
ALTER TABLE newsletter_subscribers ENABLE ROW LEVEL SECURITY;
ALTER TABLE newsletter_subscribers FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS newsletter_subscribers_admin ON newsletter_subscribers;
CREATE POLICY newsletter_subscribers_admin ON newsletter_subscribers
    USING (app_rls_bypass()) WITH CHECK (app_rls_bypass());

CREATE INDEX IF NOT EXISTS newsletter_published ON newsletter_issues(status, published_at DESC);
CREATE INDEX IF NOT EXISTS newsletter_order ON newsletter_items(issue_id, section_key, sort_order);
CREATE INDEX IF NOT EXISTS newsletter_status ON newsletter_candidate_states(status);
