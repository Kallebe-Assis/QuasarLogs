// Package config lê a configuração de inicialização (o mínimo para o processo subir).
// Tudo que o usuário pode mudar fica no banco e é editado pela interface; aqui só ficam
// o endereço do banco, as portas internas e os caminhos da instalação.
package config

import (
	"bufio"
	"os"
	"strings"
)

type Config struct {
	DatabaseURL string // QL_DATABASE_URL
	HTTPAddr    string // QL_HTTP_ADDR (padrão :7070)
	IngestAddr  string // QL_INGEST_ADDR: onde o rsyslog entrega os logs (padrão 127.0.0.1:10514)
	DataDir     string // QL_DATA_DIR (padrão /var/lib/quasarlogs)
	Helper      string // QL_HELPER: script com sudo para ações de root (vazio = indisponível)
	RsyslogConf string // QL_RSYSLOG_CONF: arquivo que o Quasar Logs gera para o rsyslog
	DiskPath    string // QL_DISK_PATH: caminho usado para medir o disco (padrão /)
	TrustProxy  bool   // QL_TRUST_PROXY: aceita X-Forwarded-For / X-Forwarded-Proto
	Dev         bool   // QL_DEV: modo desenvolvimento (Windows, sem helper)
	UpdateRepo  string // QL_UPDATE_REPO: repositório do GitHub de onde vêm as atualizações (padrão Kallebe-Assis/QuasarLogs)
	UpdateDir   string // QL_UPDATE_DIR: onde o helper (root) grava o andamento da atualização
}

// Load lê as variáveis de ambiente. Se existir um arquivo .env no diretório atual
// (uso em desenvolvimento), ele é lido antes, sem sobrescrever o que já está no ambiente.
func Load() Config {
	loadDotEnv(".env")
	loadDotEnv("/etc/quasarlogs/quasarlogs.env") // permite usar o binário na linha de comando como root
	c := Config{
		DatabaseURL: env("QL_DATABASE_URL", "postgres://quasarlogs:quasarlogs@127.0.0.1:5432/quasarlogs?sslmode=disable"),
		HTTPAddr:    env("QL_HTTP_ADDR", ":7070"),
		IngestAddr:  env("QL_INGEST_ADDR", "127.0.0.1:10514"),
		DataDir:     env("QL_DATA_DIR", "/var/lib/quasarlogs"),
		Helper:      env("QL_HELPER", ""),
		RsyslogConf: env("QL_RSYSLOG_CONF", "/etc/rsyslog.d/10-quasarlogs.conf"),
		DiskPath:    env("QL_DISK_PATH", "/"),
		TrustProxy:  envBool("QL_TRUST_PROXY", false),
		Dev:         envBool("QL_DEV", false),
		UpdateRepo:  env("QL_UPDATE_REPO", ""),
		UpdateDir:   env("QL_UPDATE_DIR", "/var/lib/quasarlogs-root/update"),
	}
	return c
}

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func envBool(k string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(k))) {
	case "1", "true", "yes", "sim", "on":
		return true
	case "0", "false", "no", "nao", "não", "off":
		return false
	}
	return def
}

func loadDotEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		if _, exists := os.LookupEnv(k); !exists {
			os.Setenv(k, v)
		}
	}
}
