PRAGMA foreign_keys = ON;

CREATE TABLE IF NOT EXISTS films (
    id INTEGER PRIMARY KEY,
    title TEXT NOT NULL UNIQUE,
    genre TEXT NOT NULL,
    description TEXT NOT NULL,
    duration INTEGER NOT NULL CHECK (duration BETWEEN 1 AND 600),
    age INTEGER NOT NULL CHECK (age IN (0, 6, 12, 16, 18)),
    art TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS halls (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    rows INTEGER NOT NULL CHECK (rows BETWEEN 1 AND 30),
    columns INTEGER NOT NULL CHECK (columns BETWEEN 1 AND 30)
);

CREATE TABLE IF NOT EXISTS screenings (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    film_id INTEGER NOT NULL REFERENCES films(id),
    hall_id INTEGER NOT NULL REFERENCES halls(id),
    starts INTEGER NOT NULL,
    ends INTEGER NOT NULL CHECK (ends > starts),
    price INTEGER NOT NULL CHECK (price BETWEEN 1 AND 100000)
);
CREATE INDEX IF NOT EXISTS screenings_by_start ON screenings(starts);
CREATE INDEX IF NOT EXISTS screenings_by_hall ON screenings(hall_id, starts);

CREATE TABLE IF NOT EXISTS staff (
    username TEXT PRIMARY KEY,
    salt BLOB NOT NULL,
    password_hash BLOB NOT NULL,
    role TEXT NOT NULL CHECK (role IN ('admin', 'cashier'))
);

CREATE TABLE IF NOT EXISTS login_sessions (
    token_hash BLOB PRIMARY KEY,
    username TEXT NOT NULL REFERENCES staff(username),
    expires INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS tickets (
    id INTEGER PRIMARY KEY,
    screening_id INTEGER NOT NULL REFERENCES screenings(id),
    seat INTEGER NOT NULL CHECK (seat > 0),
    price INTEGER NOT NULL,
    cashier TEXT NOT NULL REFERENCES staff(username),
    sold INTEGER NOT NULL,
    UNIQUE (screening_id, seat)
);

CREATE TABLE IF NOT EXISTS ticket_batch_members (
    ticket_id INTEGER PRIMARY KEY REFERENCES tickets(id),
    first_ticket_id INTEGER NOT NULL REFERENCES tickets(id),
    CHECK (ticket_id <> first_ticket_id)
);
CREATE INDEX IF NOT EXISTS ticket_batch_by_first ON ticket_batch_members(first_ticket_id);
