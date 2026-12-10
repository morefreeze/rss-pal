-- Search uses four article fields and two feed fields. Multi-column GIN
-- supports each ILIKE independently, preserving NULL and field boundaries.
-- Install in public so per-schema test databases do not own the extension.
CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public;

-- Run without a wrapping transaction (as status-migrate does). Concurrent
-- builds keep ingestion writable; table grants and RLS policies are unchanged.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_articles_search_trgm
    ON articles USING gin (title gin_trgm_ops, url gin_trgm_ops,
                           summary_brief gin_trgm_ops, content gin_trgm_ops);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_feeds_search_trgm
    ON feeds USING gin (title gin_trgm_ops, url gin_trgm_ops);

-- Ownership lives on feeds, while read/save state is a per-user overlay.
-- Existing reading_progress(user_id, article_id) already covers read joins.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_feeds_owner_id_id
    ON feeds (owner_id, id);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_user_preferences_saved_articles
    ON user_preferences (user_id, article_id)
    WHERE signal_type = 'save' AND signal_value = 1.0;

-- Match the actual smart chronological order, including its seven-day floor,
-- rather than a plain published_at index that cannot satisfy this ordering.
-- Global order also supports the bounded pinyin fallback; feed-leading order
-- supports a single subscription. id is available for stable keyset paging.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_articles_smart_published
    ON articles (DATE_TRUNC('day', GREATEST(COALESCE(published_at, fetched_at), fetched_at - INTERVAL '7 days')) DESC,
                 COALESCE(published_at, fetched_at) DESC, id DESC);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_articles_feed_smart_published
    ON articles (feed_id,
                 DATE_TRUNC('day', GREATEST(COALESCE(published_at, fetched_at), fetched_at - INTERVAL '7 days')) DESC,
                 COALESCE(published_at, fetched_at) DESC, id DESC);

-- ILIKE cannot cross PG15's RLS barrier. This narrow definer entry point
-- bypasses it only to find IDs belonging to the authenticated session user.
-- The caller still reads article bodies through ordinary RLS. Never accept a
-- user ID argument or treat app.bypass_rls as permission to search all tenants.
-- current_schema() is captured by the trusted installer, not by the caller:
-- production references public; isolated test schemas get their own function.
-- Fully qualified tables/functions/operators also prevent pg_temp/public
-- objects from being substituted inside this privileged query.
-- Creation and ACL changes are atomic (no transient PUBLIC execute privilege).
DO $install_search$
DECLARE
    target_schema text := current_schema();
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_roles
                   WHERE rolname = current_user AND (rolsuper OR rolbypassrls)) THEN
        RAISE EXCEPTION '084 search function requires a superuser or BYPASSRLS migration owner';
    END IF;

    EXECUTE format($definition$
        CREATE OR REPLACE FUNCTION %1$I.search_current_user_article_ids(p_pattern text, p_limit integer)
        RETURNS TABLE(article_id integer)
        LANGUAGE plpgsql STABLE SECURITY DEFINER ROWS 50
        SET search_path = public, pg_catalog
        SET row_security = off
        AS $body$
        DECLARE
            v_uid integer;
        BEGIN
            BEGIN
                v_uid := pg_catalog.current_setting('app.user_id', true)::pg_catalog.int4;
            EXCEPTION WHEN invalid_text_representation OR numeric_value_out_of_range THEN
                RETURN;
            END;
            IF v_uid IS NULL OR v_uid OPERATOR(pg_catalog.<=) 0
               OR p_limit IS NULL OR p_limit OPERATOR(pg_catalog.<=) 0 THEN
                RETURN;
            END IF;

            -- EXECUTE ... USING plans for this pattern on every invocation.
            -- A cached generic plan can lose GIN for selective search terms.
            RETURN QUERY EXECUTE $search$
                WITH matched AS (
                    (SELECT a.id
                     FROM %1$I.articles a JOIN %1$I.feeds f ON f.id OPERATOR(pg_catalog.=) a.feed_id
                     LEFT JOIN %1$I.hidden_articles ha ON ha.article_id OPERATOR(pg_catalog.=) a.id
                         AND ha.user_id OPERATOR(pg_catalog.=) $2
                     WHERE f.owner_id OPERATOR(pg_catalog.=) $2 AND ha.id IS NULL
                       AND (a.title OPERATOR(pg_catalog.~~*) $1 OR a.url OPERATOR(pg_catalog.~~*) $1
                            OR a.summary_brief OPERATOR(pg_catalog.~~*) $1 OR a.content OPERATOR(pg_catalog.~~*) $1)
                     ORDER BY pg_catalog.date_trunc('day', GREATEST(COALESCE(a.published_at, a.fetched_at), a.fetched_at OPERATOR(pg_catalog.-) INTERVAL '7 days')) DESC,
                              COALESCE(a.published_at, a.fetched_at) DESC
                     LIMIT $3)
                    UNION
                    (SELECT a.id
                     FROM %1$I.feeds f JOIN %1$I.articles a ON a.feed_id OPERATOR(pg_catalog.=) f.id
                     LEFT JOIN %1$I.hidden_articles ha ON ha.article_id OPERATOR(pg_catalog.=) a.id
                         AND ha.user_id OPERATOR(pg_catalog.=) $2
                     WHERE f.owner_id OPERATOR(pg_catalog.=) $2 AND ha.id IS NULL
                       AND (f.title OPERATOR(pg_catalog.~~*) $1 OR f.url OPERATOR(pg_catalog.~~*) $1)
                     ORDER BY pg_catalog.date_trunc('day', GREATEST(COALESCE(a.published_at, a.fetched_at), a.fetched_at OPERATOR(pg_catalog.-) INTERVAL '7 days')) DESC,
                              COALESCE(a.published_at, a.fetched_at) DESC
                     LIMIT $3)
                )
                SELECT a.id FROM matched m JOIN %1$I.articles a ON a.id OPERATOR(pg_catalog.=) m.id
                ORDER BY pg_catalog.date_trunc('day', GREATEST(COALESCE(a.published_at, a.fetched_at), a.fetched_at OPERATOR(pg_catalog.-) INTERVAL '7 days')) DESC,
                         COALESCE(a.published_at, a.fetched_at) DESC
                LIMIT $3
            $search$ USING p_pattern, v_uid, p_limit;
        END
        $body$
    $definition$, target_schema);
    EXECUTE format('ALTER FUNCTION %I.search_current_user_article_ids(text, integer) OWNER TO %I', target_schema, current_user);
    EXECUTE format('REVOKE ALL ON FUNCTION %I.search_current_user_article_ids(text, integer) FROM PUBLIC', target_schema);
    EXECUTE format('GRANT EXECUTE ON FUNCTION %I.search_current_user_article_ids(text, integer) TO rsspal_app', target_schema);
END
$install_search$;
