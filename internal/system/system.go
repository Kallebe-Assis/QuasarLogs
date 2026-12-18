// Package system faz a ponte com a máquina: gera a configuração do rsyslog, lê e altera
// a rede do contêiner e consulta serviços e disco. Tudo que precisa de root passa pelo
// helper (deploy/helper/ql-helper), chamado via sudo com uma lista fechada de comandos.
package system

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Kallebe-Assis/QuasarLogs/internal/settings"
)

var ErrUnavailable = errors.New("ação indisponível neste ambiente (helper do sistema não instalado)")

type System struct {
	Helper      string
	DataDir     string
	RsyslogConf string
	IngestAddr  string
	DiskPath    string
}

func (s *System) HelperAvailable() bool {
	if s.Helper == "" {
		return false
	}
	_, err := os.Stat(s.Helper)
	return err == nil
}

// runHelper executa o helper (com sudo quando o processo não é root).
func (s *System) runHelper(ctx context.Context, args ...string) (string, error) {
	if !s.HelperAvailable() {
		return "", ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	if os.Geteuid() == 0 {
		cmd = exec.CommandContext(ctx, s.Helper, args...)
	} else {
		cmd = exec.CommandContext(ctx, "sudo", append([]string{"-n", s.Helper}, args...)...)
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	text := strings.TrimSpace(out.String())
	if err != nil {
		if text == "" {
			text = err.Error()
		}
		return text, fmt.Errorf("%s", text)
	}
	return text, nil
}

// stage grava um arquivo na pasta de preparação, de onde o helper aceita copiar.
func (s *System) stage(name, content string) (string, error) {
	dir := filepath.Join(s.DataDir, "staging")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}
	p := filepath.Join(dir, name)
	return p, os.WriteFile(p, []byte(content), 0o640)
}

// ServiceActive diz se um serviço do systemd está ativo ("active", "inactive", "failed"...).
func ServiceActive(ctx context.Context, name string) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "systemctl", "is-active", name).Output()
	st := strings.TrimSpace(string(out))
	if st == "" && err != nil {
		return "desconhecido"
	}
	return st
}

// ---------------- rsyslog ----------------

// RsyslogConfig gera o arquivo do rsyslog para as portas configuradas. As entradas usam um
// ruleset próprio, então os logs locais do contêiner continuam indo para /var/log normalmente.
func (s *System) RsyslogConfig(cfg settings.Syslog) string {
	host, port, err := net.SplitHostPort(s.IngestAddr)
	if err != nil {
		host, port = "127.0.0.1", "10514"
	}
	if host == "" || host == "0.0.0.0" {
		host = "127.0.0.1"
	}
	var b strings.Builder
	b.WriteString("# Gerado pelo Quasar Logs. NÃO edite à mão: altere em Configurações > Coleta.\n\n")
	b.WriteString(`template(name="QuasarLogsJSON" type="list") {
  constant(value="{\"ip\":\"")   property(name="fromhost-ip" format="json")
  constant(value="\",\"host\":\"") property(name="hostname" format="json")
  constant(value="\",\"ts\":\"")   property(name="timereported" dateFormat="rfc3339" format="json")
  constant(value="\",\"rts\":\"")  property(name="timegenerated" dateFormat="rfc3339" format="json")
  constant(value="\",\"fac\":\"")  property(name="syslogfacility" format="json")
  constant(value="\",\"sev\":\"")  property(name="syslogseverity" format="json")
  constant(value="\",\"app\":\"")  property(name="programname" format="json")
  constant(value="\",\"msg\":\"")  property(name="msg" format="json")
  constant(value="\"}\n")
}

ruleset(name="quasarlogs") {
  action(type="omfwd" target="` + host + `" port="` + port + `" protocol="tcp"
         template="QuasarLogsJSON"
         queue.type="LinkedList" queue.size="200000" queue.dequeueBatchSize="1000"
         queue.filename="quasarlogs_fila" queue.maxDiskSpace="2g"
         queue.saveOnShutdown="on"
         action.resumeRetryCount="-1" action.resumeInterval="5")
  stop
}
`)
	if cfg.UDPEnabled {
		fmt.Fprintf(&b, "\nmodule(load=\"imudp\")\ninput(type=\"imudp\" port=\"%d\" ruleset=\"quasarlogs\" rcvbufSize=\"4m\")\n", cfg.UDPPort)
	}
	if cfg.TCPEnabled {
		fmt.Fprintf(&b, "\nmodule(load=\"imtcp\")\ninput(type=\"imtcp\" port=\"%d\" ruleset=\"quasarlogs\")\n", cfg.TCPPort)
	}
	return b.String()
}

// RsyslogInSync diz se o arquivo instalado é igual ao que as configurações geram.
func (s *System) RsyslogInSync(cfg settings.Syslog) bool {
	cur, err := os.ReadFile(s.RsyslogConf)
	return err == nil && string(cur) == s.RsyslogConfig(cfg)
}

// ApplyRsyslog instala a configuração nova; o helper valida com rsyslogd -N1 e desfaz se falhar.
func (s *System) ApplyRsyslog(ctx context.Context, cfg settings.Syslog) (string, error) {
	p, err := s.stage("rsyslog.conf", s.RsyslogConfig(cfg))
	if err != nil {
		return "", err
	}
	return s.runHelper(ctx, "rsyslog-apply", p)
}

func (s *System) RestartRsyslog(ctx context.Context) (string, error) {
	return s.runHelper(ctx, "rsyslog-restart")
}

// StartUpdate pede ao helper para rodar o atualizar.sh com o pacote desse endereço (Release do GitHub).
func (s *System) StartUpdate(ctx context.Context, url, label string) error {
	_, err := s.runHelper(ctx, "update-start", url, label)
	return err
}
