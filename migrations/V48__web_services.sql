-- Web services of the site and who may open them (docs/contracts/services.md, ITMO.Widgets ADR 0052). Rows are
-- written only through the admin routes: the names of closed services stay out of this repository.
CREATE TABLE services (
    id text PRIMARY KEY,
    path text NOT NULL,
    name text NOT NULL,
    icon text NOT NULL,
    visibility text NOT NULL,
    roles text[] NOT NULL,
    client_id text,
    secret_hash char(64) NOT NULL,
    CONSTRAINT uq_services_path UNIQUE (path),
    CONSTRAINT uq_services_client UNIQUE (client_id),
    CONSTRAINT fk_services_client FOREIGN KEY (client_id) REFERENCES connection_clients (id),
    CONSTRAINT ck_services_id CHECK (id ~ '^[a-z0-9][a-z0-9-]{0,31}$'),
    CONSTRAINT ck_services_path CHECK (path ~ '^/[a-z0-9][a-z0-9-]{0,31}$'),
    CONSTRAINT ck_services_name CHECK (char_length(name) BETWEEN 1 AND 60),
    CONSTRAINT ck_services_icon CHECK (icon LIKE 'data:image/%' AND char_length(icon) <= 8192),
    CONSTRAINT ck_services_visibility CHECK (visibility IN ('public', 'closed')),
    CONSTRAINT ck_services_roles CHECK (cardinality(roles) BETWEEN 1 AND 10),
    -- A role decides the pairing of the linked client, so everyone else would be locked out of a public service.
    CONSTRAINT ck_services_client CHECK (client_id IS NULL OR visibility = 'closed')
);

-- One role per person and service. The key is the ISU number, not the account: a role may be granted before the
-- person first signs in.
CREATE TABLE service_access (
    service_id text NOT NULL,
    isu integer NOT NULL,
    role text NOT NULL,
    granted_by integer NOT NULL,
    granted_at timestamp(6) with time zone NOT NULL,
    PRIMARY KEY (service_id, isu),
    CONSTRAINT fk_service_access_service FOREIGN KEY (service_id) REFERENCES services (id),
    CONSTRAINT ck_service_access_role CHECK (role ~ '^[a-z][a-z0-9_-]{0,31}$')
);
CREATE INDEX idx_service_access_isu ON service_access (isu);

-- The iw_sso cookie of a browser: only its SHA-256, gone with the browser's connection.
CREATE TABLE sso_sessions (
    token_hash char(64) PRIMARY KEY,
    connection_id uuid NOT NULL,
    created_at timestamp(6) with time zone NOT NULL,
    CONSTRAINT fk_sso_sessions_connection FOREIGN KEY (connection_id) REFERENCES connections (id) ON DELETE CASCADE
);
CREATE INDEX idx_sso_sessions_connection ON sso_sessions (connection_id);
