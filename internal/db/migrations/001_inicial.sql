-- Estrutura inicial do Quasar Logs.

CREATE TABLE settings (
    key        text PRIMARY KEY,
    value      jsonb NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE users (
    id            serial PRIMARY KEY,
    username      text NOT NULL UNIQUE,
    name          text NOT NULL,
    password_hash text NOT NULL,
    role          text NOT NULL CHECK (role IN ('admin', 'operator')),
    active        boolean NOT NULL DEFAULT true,
    created_at    timestamptz NOT NULL DEFAULT now(),
    last_login_at timestamptz
);

CREATE TABLE sessions (
    token_hash   bytea PRIMARY KEY,
    user_id      integer NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at   timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL,
    ip           text NOT NULL DEFAULT '',
    user_agent   text NOT NULL DEFAULT ''
);
CREATE INDEX sessions_user_idx ON sessions(user_id);

-- Equipamentos autorizados (whitelist). source = manual | netquasar.
CREATE TABLE devices (
    id            serial PRIMARY KEY,
    ip            inet NOT NULL UNIQUE,
    name          text NOT NULL,
    description   text NOT NULL DEFAULT '',
    kind          text NOT NULL DEFAULT 'outro',
    vendor        text NOT NULL DEFAULT '',
    enabled       boolean NOT NULL DEFAULT true,
    source        text NOT NULL DEFAULT 'manual',
    external_id   text,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    last_log_at   timestamptz,
    last_hostname text NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX devices_source_ext_idx ON devices(source, external_id) WHERE external_id IS NOT NULL;

-- IPs fora da whitelist que tentaram enviar logs (os logs deles são descartados).
CREATE TABLE unknown_sources (
    ip            inet PRIMARY KEY,
    first_seen    timestamptz NOT NULL,
    last_seen     timestamptz NOT NULL,
    hits          bigint NOT NULL DEFAULT 0,
    last_hostname text NOT NULL DEFAULT '',
    last_message  text NOT NULL DEFAULT ''
);

-- Contadores por hora (alimentam o dashboard sem varrer a tabela de logs).
CREATE TABLE log_stats_hourly (
    hour      timestamptz NOT NULL,
    device_id integer NOT NULL,
    severity  smallint NOT NULL,
    count     bigint NOT NULL,
    PRIMARY KEY (hour, device_id, severity)
);

-- Logs: particionada por dia (UTC). A retenção apaga partições inteiras.
CREATE SEQUENCE logs_id_seq;
CREATE TABLE logs (
    id          bigint NOT NULL DEFAULT nextval('logs_id_seq'),
    received_at timestamptz NOT NULL,
    reported_at timestamptz,
    device_id   integer,
    source_ip   inet NOT NULL,
    hostname    text NOT NULL DEFAULT '',
    facility    smallint NOT NULL DEFAULT 1,
    severity    smallint NOT NULL DEFAULT 6,
    program     text NOT NULL DEFAULT '',
    message     text NOT NULL
) PARTITION BY RANGE (received_at);
CREATE TABLE logs_default PARTITION OF logs DEFAULT;
CREATE INDEX logs_received_idx ON logs (received_at DESC, id DESC);
CREATE INDEX logs_device_idx ON logs (device_id, received_at DESC);

CREATE TABLE audit_events (
    id       bigserial PRIMARY KEY,
    at       timestamptz NOT NULL DEFAULT now(),
    user_id  integer,
    username text NOT NULL DEFAULT '',
    action   text NOT NULL,
    detail   jsonb NOT NULL DEFAULT '{}',
    ip       text NOT NULL DEFAULT ''
);
CREATE INDEX audit_events_at_idx ON audit_events(at DESC);

CREATE TABLE webhook_deliveries (
    id        bigserial PRIMARY KEY,
    at        timestamptz NOT NULL DEFAULT now(),
    event     text NOT NULL DEFAULT '',
    ok        boolean NOT NULL,
    devices   integer NOT NULL DEFAULT 0,
    error     text NOT NULL DEFAULT '',
    remote_ip text NOT NULL DEFAULT ''
);
CREATE INDEX webhook_deliveries_at_idx ON webhook_deliveries(at DESC);
