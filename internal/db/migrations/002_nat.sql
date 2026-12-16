-- NAT agrupado (CGNAT). O Hillstone manda duas linhas por conexão («NAT444:sessionbased» e
-- «Traffic@FLOW: NAT: ... snat to»). Em vez de guardar cada linha, o Quasar Logs junta as conexões de cada
-- (IP privado, IP público) numa janela de alguns minutos e grava UMA linha com a lista das portas públicas usadas.
-- A consulta «IP público + porta + horário → IP privado» continua exata (a porta precisa estar na lista).
CREATE SEQUENCE nat_sessions_id_seq;
CREATE TABLE nat_sessions (
    id          bigint NOT NULL DEFAULT nextval('nat_sessions_id_seq'),
    received_at timestamptz NOT NULL,          -- primeira conexão do grupo
    last_at     timestamptz NOT NULL,          -- última conexão do grupo
    device_id   integer,
    source_ip   inet NOT NULL,                 -- equipamento que mandou o log
    private_ip  inet NOT NULL,
    public_ip   inet NOT NULL,
    ports       integer[] NOT NULL,            -- portas públicas usadas (ordenadas, sem repetição)
    hits        integer NOT NULL DEFAULT 1,    -- linhas de log recebidas que entraram no grupo
    protocols   text NOT NULL DEFAULT ''
) PARTITION BY RANGE (received_at);
CREATE TABLE nat_sessions_default PARTITION OF nat_sessions DEFAULT;
CREATE INDEX nat_sessions_public_idx ON nat_sessions (public_ip, received_at);
CREATE INDEX nat_sessions_private_idx ON nat_sessions (private_ip, received_at);
CREATE INDEX nat_sessions_received_idx ON nat_sessions (received_at DESC, id DESC);
