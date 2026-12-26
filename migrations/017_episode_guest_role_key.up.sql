-- The primary key left out role, so one person could not be both guest and host
-- of an episode: saving the second role replaced the first. SQLite can't alter a
-- primary key, so rebuild the table. Dropping it drops its index (migration 016).
CREATE TABLE episode_guests_new (
    episode_id INTEGER NOT NULL REFERENCES episodes(id) ON DELETE CASCADE,
    guest_id INTEGER NOT NULL REFERENCES guests(id) ON DELETE CASCADE,
    role TEXT NOT NULL DEFAULT 'guest',
    PRIMARY KEY (episode_id, guest_id, role)
);
INSERT INTO episode_guests_new (episode_id, guest_id, role)
    SELECT episode_id, guest_id, role FROM episode_guests;
DROP TABLE episode_guests;
ALTER TABLE episode_guests_new RENAME TO episode_guests;
CREATE INDEX idx_episode_guests_guest_id ON episode_guests(guest_id);
