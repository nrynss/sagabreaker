-- One row per logical dispatch. A NULL actual continues to hold the full
-- estimate through restarts. Keep billing independent of content deletion.
CREATE TABLE inference_charges (
    ref TEXT PRIMARY KEY NOT NULL,
    day TEXT NOT NULL,
    administrator INTEGER NOT NULL,
    reader_hash BLOB NOT NULL,
    work_hash BLOB NOT NULL,
    model TEXT NOT NULL,
    input_rate INTEGER NOT NULL,
    cached_rate INTEGER NOT NULL,
    output_rate INTEGER NOT NULL,
    estimate INTEGER NOT NULL CHECK(estimate >= 0),
    actual INTEGER CHECK(actual >= 0),
    input INTEGER,
    cached INTEGER,
    output INTEGER,
    reasoning INTEGER
);
CREATE INDEX charges_by_day ON inference_charges(day, administrator);
