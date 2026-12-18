-- Append-only: never edit a migration once it has been applied anywhere (AGENTS.md rule 9).
-- Client certificates issued by `soloist-hub cert issue`. The hub checks a presented
-- certificate's serial here, so revoking one takes effect on the next request.

CREATE TABLE client_certs (
    id         INTEGER PRIMARY KEY,
    serial     TEXT NOT NULL UNIQUE, -- hex, as x509 serial numbers print
    name       TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL,
    revoked_at INTEGER
) STRICT;
