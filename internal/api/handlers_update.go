package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Kallebe-Assis/QuasarLogs/internal/system"
)

// ---------------- atualizações (Configurações > Sistema) ----------------

func (s *Server) updateState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.Update.State())
}

func (s *Server) updateCheck(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 30*time.Second)
	defer cancel()
	s.Update.Check(ctx) // o erro vai no estado (campo error)
	writeJSON(w, 200, s.Update.State())
}

func (s *Server) updateApply(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Tag string `json:"tag"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	rel, ok := s.Update.Find(strings.TrimSpace(in.Tag))
	if !ok {
		writeErr(w, 400, "versão não encontrada: clique em «Verificar agora» e tente de novo")
		return
	}
	if run := s.Update.ReadRun(); run != nil && run.Running {
		writeErr(w, 409, "já há uma atualização em andamento")
		return
	}
	label := rel.Version
	if rel.Commit != "" {
		label += " (" + rel.Commit + ")"
	}
	if err := s.Sys.StartUpdate(r.Context(), rel.URL, label); err != nil {
		if errors.Is(err, system.ErrUnavailable) {
			writeErr(w, 501, err.Error())
			return
		}
		writeErr(w, 400, "não consegui iniciar a atualização: "+err.Error())
		return
	}
	s.record(r, "sistema.atualizacao_iniciada", map[string]any{"versao": label, "tag": rel.Tag})
	writeJSON(w, 200, s.Update.State())
}

// updateAvailableFor: só administradores veem o aviso de versão nova.
func (s *Server) updateAvailableFor(r *http.Request) string {
	if u := userFrom(r); u == nil || u.Role != "admin" || s.Update == nil {
		return ""
	}
	return s.Update.UpdateAvailable()
}
