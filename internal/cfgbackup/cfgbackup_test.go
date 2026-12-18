package cfgbackup

// Precisa de um PostgreSQL DESCARTÁVEL (o schema public é apagado): QL_TEST_DB='postgres://…' go test ./internal/cfgbackup/

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/Kallebe-Assis/QuasarLogs/internal/db"
)

func TestExportImportRoundTrip(t *testing.T) {
	url := os.Getenv("QL_TEST_DB")
	if url == "" {
		t.Skip("QL_TEST_DB não definido")
	}
	ctx := context.Background()
	pool, err := db.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	reset := func() {
		if _, err := pool.Exec(ctx, `DROP SCHEMA public CASCADE; CREATE SCHEMA public`); err != nil {
			t.Fatal(err)
		}
		if err := db.Migrate(ctx, pool); err != nil {
			t.Fatal(err)
		}
	}
	must := func(sql string) {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(sql, err)
		}
	}
	reset()
	must(`INSERT INTO settings(key,value) VALUES ('general','{"system_name":"Logs Origem"}'),('lixo','{}')`)
	must(`INSERT INTO devices(ip,name,kind,source,external_id) VALUES ('192.168.1.1','CGN-01','appliance','netquasar','nq-7'),('10.0.0.2','Core','roteador','manual',NULL)`)
	must(`INSERT INTO device_ips(ip,device_id,note) SELECT '172.25.0.1', id, 'mgt' FROM devices WHERE ip='192.168.1.1'`)
	must(`INSERT INTO users(username,name,password_hash,role) VALUES ('Admin','Admin','$2a$10$hash','admin')`)
	raw, _, err := Export(ctx, pool, "teste")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"kind":"quasarlogs_configuration"`) {
		t.Fatal(string(raw[:200]))
	}

	reset()
	must(`INSERT INTO devices(ip,name) VALUES ('10.0.0.2','nome antigo'),('10.9.9.9','fica')`)
	must(`INSERT INTO users(username,name,password_hash,role) VALUES ('admin','Outro','x','operator')`)
	res, err := Import(ctx, pool, raw, ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Devices != 2 || res.DeviceIPs != 1 || res.Users != 0 || res.Settings != 1 || len(res.Skipped) != 1 {
		t.Fatalf("%+v", *res)
	}
	var n int
	var name, role string
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM devices`).Scan(&n)
	_ = pool.QueryRow(ctx, `SELECT name FROM devices WHERE ip='10.0.0.2'`).Scan(&name)
	if n != 3 || name != "Core" {
		t.Fatalf("equipamentos: %d %q (nada é apagado; o do backup atualiza)", n, name)
	}
	_ = pool.QueryRow(ctx, `SELECT role FROM users WHERE lower(username)='admin'`).Scan(&role)
	if role != "operator" {
		t.Fatal("sem a opção, usuários não mudam")
	}
	if res, err = Import(ctx, pool, raw, ImportOptions{Users: true}); err != nil || res.Users != 1 {
		t.Fatal(err, res)
	}
	_ = pool.QueryRow(ctx, `SELECT role FROM users WHERE lower(username)='admin'`).Scan(&role)
	if role != "admin" {
		t.Fatal("com a opção, o usuário volta como no backup")
	}
	if _, err := Import(ctx, pool, []byte(`{"_schema":{"kind":"netquasar_system_configuration"}}`), ImportOptions{}); err == nil || !strings.Contains(err.Error(), "NetQuasar") {
		t.Fatal("backup do NetQuasar deve ser recusado com motivo claro:", err)
	}
}
