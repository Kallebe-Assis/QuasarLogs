// Quasar Logs: coleta de logs Syslog de equipamentos de rede para provedores.
//
//	quasarlogs                       sobe o serviço (API + interface + ingestão)
//	quasarlogs version               mostra a versão
//	quasarlogs rsyslog-config        imprime a configuração do rsyslog com as portas padrão
//	quasarlogs reset-password USER   gera uma senha nova para o usuário (recuperação de acesso)
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Kallebe-Assis/QuasarLogs/internal/api"
	"github.com/Kallebe-Assis/QuasarLogs/internal/buildinfo"
	"github.com/Kallebe-Assis/QuasarLogs/internal/cfgbackup"
	"github.com/Kallebe-Assis/QuasarLogs/internal/config"
	"github.com/Kallebe-Assis/QuasarLogs/internal/db"
	"github.com/Kallebe-Assis/QuasarLogs/internal/ingest"
	"github.com/Kallebe-Assis/QuasarLogs/internal/license"
	"github.com/Kallebe-Assis/QuasarLogs/internal/maint"
	"github.com/Kallebe-Assis/QuasarLogs/internal/nat"
	"github.com/Kallebe-Assis/QuasarLogs/internal/settings"
	"github.com/Kallebe-Assis/QuasarLogs/internal/store"
	"github.com/Kallebe-Assis/QuasarLogs/internal/system"
	"github.com/Kallebe-Assis/QuasarLogs/internal/update"
	"github.com/Kallebe-Assis/QuasarLogs/internal/web"
)

func main() {
	log.SetFlags(log.LstdFlags)
	cfg := config.Load()
	sys := &system.System{Helper: cfg.Helper, DataDir: cfg.DataDir, RsyslogConf: cfg.RsyslogConf, IngestAddr: cfg.IngestAddr, DiskPath: cfg.DiskPath}

	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version", "--version", "-v":
			fmt.Printf("Quasar Logs %s %s %s\n", buildinfo.Version, buildinfo.Commit, buildinfo.BuildDate)
			return
		case "rsyslog-config":
			fmt.Print(sys.RsyslogConfig(settings.Defaults().Syslog))
			return
		case "reset-password":
			if len(os.Args) < 3 {
				log.Fatal("uso: quasarlogs reset-password USUARIO")
			}
			resetPassword(cfg, os.Args[2])
			return
		default:
			log.Fatalf("comando desconhecido: %s", os.Args[1])
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	log.Printf("Quasar Logs %s iniciando", buildinfo.Version)
	pool, err := db.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Fatal(err)
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		log.Fatalf("migrações: %v", err)
	}

	st := &store.Store{Pool: pool}
	sm := settings.NewManager(pool)
	if err := sm.Load(ctx); err != nil {
		log.Fatalf("configurações: %v", err)
	}

	// pool separado para quem grava (ingestão, NAT, manutenção): consultas e exportações pesadas na interface
	// não podem tomar todas as conexões e travar a gravação dos logs
	wpool, err := db.ConnectN(ctx, cfg.DatabaseURL, 5)
	if err != nil {
		log.Fatal(err)
	}
	defer wpool.Close()

	ing := ingest.New(wpool, cfg.IngestAddr, cfg.DataDir)
	ing.SetWhitelistEnabled(sm.Get().Syslog.WhitelistEnabled)

	auditFn := func(c context.Context, action string, detail map[string]any) {
		st.Audit(c, nil, "sistema", action, detail, "")
	}
	// NAT por conexão (CGNAT): agrupado em nat_sessions em vez de uma linha por conexão
	natAgg := nat.New(wpool, cfg.DataDir, auditFn)
	natAgg.Configure(sm.Get().Nat.Mode, sm.Get().Nat.WindowMinutes)
	ing.SetNat(natAgg)

	mw := maint.New(wpool, sm, cfg.DiskPath, auditFn)
	mw.SetNat(natAgg)
	mw.RunOnce(ctx) // cria as partições antes de começar a gravar

	// mantém o rsyslog alinhado com as configurações (também leva ajustes de versões novas)
	if sys.HelperAvailable() && !sys.RsyslogInSync(sm.Get().Syslog) {
		if out, err := sys.ApplyRsyslog(ctx, sm.Get().Syslog); err != nil {
			log.Printf("rsyslog: não consegui aplicar a configuração: %v", err)
		} else {
			log.Printf("rsyslog: configuração aplicada %s", out)
		}
	}

	// o agrupador de NAT só encerra depois da ingestão (para gravar o que ainda chegar)
	natCtx, natStop := context.WithCancel(context.Background())
	natDone := make(chan struct{})
	go func() { natAgg.Run(natCtx); close(natDone) }()

	ingestDone := make(chan struct{})
	go func() {
		if err := ing.Run(ctx); err != nil {
			log.Printf("ingest parou: %v", err)
			stop()
		}
		close(ingestDone)
	}()
	go mw.Run(ctx)

	// licença da Central NQ: primeiro check-in (até 15 s) antes de abrir a interface; depois a cada 5 min
	lic := license.New(cfg.DataDir, buildinfo.Version)
	// backup de configuração para a Central (diário e quando ela pede); o estado vai no check-in
	backup := cfgbackup.NewRunner(pool, lic, buildinfo.Version, cfg.DataDir)
	lic.SetConfigBackup(func() any { return backup.State() }, backup.Request)
	lic.Start(ctx)
	go backup.Run(ctx)

	// procura versões novas no GitHub (1 min depois de subir e a cada 12 h)
	upd := update.New(cfg.UpdateRepo, cfg.UpdateDir)
	upd.Start(ctx)

	srv := &api.Server{Cfg: cfg, Pool: pool, Store: st, Settings: sm, Ingest: ing, Maint: mw, Nat: natAgg, Sys: sys, Web: web.FS(), License: lic, Update: upd, Backup: backup}
	// sem WriteTimeout: as exportações de CSV podem levar minutos
	httpSrv := &http.Server{Addr: cfg.HTTPAddr, Handler: srv.Router(), ReadHeaderTimeout: 15 * time.Second,
		ReadTimeout: 60 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 64 << 10}
	go srv.RunNetQuasarPull(ctx) // importação periódica do NetQuasar (export.json), se configurada
	go func() {
		log.Printf("interface web em %s", cfg.HTTPAddr)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("http: %v", err)
			stop()
		}
	}()

	<-ctx.Done()
	log.Printf("encerrando...")
	shut, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	httpSrv.Shutdown(shut)
	select {
	case <-ingestDone:
	case <-time.After(40 * time.Second): // pior caso: lotes na fila, cada um com 5 s de tentativa antes de ir para o arquivo
		log.Printf("ingest não terminou a tempo")
	}
	natStop()
	select {
	case <-natDone:
	case <-time.After(15 * time.Second):
		log.Printf("nat: não terminou a gravação a tempo")
	}
}

func resetPassword(cfg config.Config, username string) {
	ctx := context.Background()
	pool, err := db.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Fatal(err)
	}
	defer pool.Close()
	st := &store.Store{Pool: pool}
	u, err := st.UserByUsername(ctx, username)
	if err != nil {
		log.Fatalf("usuário %q não encontrado", username)
	}
	b := make([]byte, 6)
	rand.Read(b)
	pw := hex.EncodeToString(b)
	if err := st.SetPassword(ctx, u.ID, pw); err != nil {
		log.Fatal(err)
	}
	pool.Exec(ctx, `UPDATE users SET active=true WHERE id=$1`, u.ID)
	st.DeleteUserSessions(ctx, u.ID, "")
	st.Audit(ctx, nil, "linha-de-comando", "usuario.redefiniu_senha", map[string]any{"usuario": u.Username}, "")
	fmt.Printf("Nova senha de %s: %s\n", u.Username, pw)
}
