-- Integração com o webhook nativo do NetQuasar (docs/WEBHOOK-NETQUASAR.md).
-- IPs extras do equipamento no NetQuasar (extra_ips): também entram na whitelist e os logs vindos deles
-- ficam no mesmo equipamento (ex.: Hillstone que manda o syslog pela interface de gerência).
CREATE TABLE device_ips (
    ip         inet PRIMARY KEY,
    device_id  integer NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    note       text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX device_ips_device_idx ON device_ips(device_id);

-- Última sincronização completa (sync_id do NetQuasar) em que o equipamento veio. No último lote, os que não
-- vieram nessa sincronização são desativados (se a opção estiver ligada).
ALTER TABLE devices ADD COLUMN nq_sync_id text;
