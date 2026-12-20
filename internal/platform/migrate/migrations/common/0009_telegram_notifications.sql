ALTER TABLE dm_notifications ADD COLUMN channel TEXT NOT NULL DEFAULT 'email';
DROP INDEX dm_notifications_pending_uidx;
CREATE UNIQUE INDEX dm_notifications_pending_uidx
    ON dm_notifications (user_id, conversation_id, channel) WHERE sent_at IS NULL;
DROP INDEX dm_notifications_due_idx;
CREATE INDEX dm_notifications_due_idx ON dm_notifications (channel, due_at) WHERE sent_at IS NULL;
ALTER TABLE user_subscriptions ADD COLUMN last_notified_ms BIGINT NOT NULL DEFAULT 0;

UPDATE app_meta SET schema_version = 9 WHERE id = 1;
