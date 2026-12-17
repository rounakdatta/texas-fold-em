-- +goose Up
-- Each credit card's bills, from fold.money (internal/integration/bills):
-- what is to pay, by when, and whether it was paid. A bill is one of fold's
-- billing cycles, which keeps its id from the day it starts. Dates are
-- YYYY-MM-DD in IST, '' for none; times are RFC 3339.
CREATE TABLE bills (
    cycle_uuid     TEXT PRIMARY KEY,
    card_id        TEXT NOT NULL,              -- fold_accounts.fold_account_id
    name           TEXT NOT NULL,              -- "Kestrel Sky card"
    statement_date TEXT NOT NULL,
    due_date       TEXT NOT NULL DEFAULT '',   -- '' until the statement is in
    amount_paise   INTEGER NOT NULL,           -- what the statement asks for; what was spent, until it is in
    minimum_paise  INTEGER NOT NULL DEFAULT 0,
    status         TEXT NOT NULL CHECK (status IN ('upcoming', 'due', 'unseen', 'paid', 'settled', 'carried')),
    status_at      TEXT NOT NULL,              -- when the status last changed
    paid_on        TEXT NOT NULL DEFAULT '',
    payments       TEXT NOT NULL DEFAULT '[]', -- the bank debits that paid it (bills.Payment)
    raw_payload    TEXT NOT NULL               -- the cycle as fold last sent it
);

-- When the bills were last looked at, and how far the banks' data went then.
CREATE TABLE bill_checks (
    id          INTEGER PRIMARY KEY CHECK (id = 1),
    checked_at  TEXT NOT NULL,
    banks_as_of TEXT NOT NULL DEFAULT ''
);

-- +goose Down
DROP TABLE bill_checks;
DROP TABLE bills;
