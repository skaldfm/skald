-- Who created a guest or sponsorship. One that isn't linked to any show is only
-- visible to its creator and admins. Existing rows have no known creator, so
-- unlinked ones become admin-only.
ALTER TABLE guests ADD COLUMN created_by INTEGER REFERENCES users(id) ON DELETE SET NULL;
ALTER TABLE sponsorships ADD COLUMN created_by INTEGER REFERENCES users(id) ON DELETE SET NULL;
