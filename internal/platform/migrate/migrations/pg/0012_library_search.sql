CREATE INDEX IF NOT EXISTS books_title_prefix_idx ON public.books (search_title text_pattern_ops);
CREATE INDEX IF NOT EXISTS authors_name_prefix_idx ON public.authors (search_full_name text_pattern_ops);
CREATE INDEX IF NOT EXISTS series_title_prefix_idx ON public.series (search_title text_pattern_ops);

DO $$
DECLARE
    extension_schema text;
BEGIN
    BEGIN
        CREATE EXTENSION IF NOT EXISTS pg_trgm;
    EXCEPTION WHEN insufficient_privilege OR undefined_file OR feature_not_supported THEN
        RAISE NOTICE 'pg_trgm unavailable; substring search will use existing indexes';
    END;

    SELECT n.nspname INTO extension_schema
    FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace
    WHERE e.extname = 'pg_trgm';
    IF extension_schema IS NOT NULL THEN
        BEGIN
            EXECUTE format('CREATE INDEX IF NOT EXISTS books_title_trgm_idx ON public.books USING gin (search_title %I.gin_trgm_ops)', extension_schema);
            EXECUTE format('CREATE INDEX IF NOT EXISTS authors_name_trgm_idx ON public.authors USING gin (search_full_name %I.gin_trgm_ops)', extension_schema);
            EXECUTE format('CREATE INDEX IF NOT EXISTS series_title_trgm_idx ON public.series USING gin (search_title %I.gin_trgm_ops)', extension_schema);
        EXCEPTION WHEN insufficient_privilege OR undefined_object THEN
            RAISE NOTICE 'pg_trgm operator classes unavailable; substring search will use existing indexes';
        END;
    END IF;
END $$;

UPDATE app_meta SET schema_version = 12 WHERE id = 1;
