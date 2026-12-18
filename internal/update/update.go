// Package update procura versões novas do Quasar Logs nas Releases do GitHub e dispara a atualização
// pela interface. A atualização em si é o atualizar.sh de sempre (cópias de segurança, verificações e
// volta automática para a versão anterior se algo falhar), rodado pelo helper numa unidade própria do
// systemd: ela continua mesmo quando o serviço do Quasar Logs para e reinicia no meio do caminho.
//
// O GitHub Actions publica uma Release "build-<commit>" a cada push na main (e "v*" para tags). A versão
// instalada é identificada pelo commit gravado no binário (buildinfo.Commit).
package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Kallebe-Assis/QuasarLogs/internal/buildinfo"
)

// DefaultRepo é o repositório público de onde vêm os pacotes (QL_UPDATE_REPO troca).
const DefaultRepo = "Kallebe-Assis/QuasarLogs"

// Release é uma versão publicada que tem o pacote linux-amd64.
type Release struct {
	Tag         string    `json:"tag"`
	Name        string    `json:"name"`
	Version     string    `json:"version"` // do nome do pacote (quasarlogs-0.2.0-linux-amd64.tar.gz)
	Commit      string    `json:"commit"`  // build-<commit>; vazio em tags v*
	PublishedAt time.Time `json:"published_at"`
	Notes       string    `json:"notes"`
	URL         string    `json:"-"`
	Size        int64     `json:"size"`
	Page        string    `json:"page"` // página da Release no GitHub
}

type Current struct {
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	BuildDate string `json:"build_date"`
}

// Run é a última atualização disparada pela interface (lida dos arquivos que o helper grava).
type Run struct {
	Running   bool       `json:"running"`
	StartedAt *time.Time `json:"started_at,omitempty"`
	Finished  bool       `json:"finished"`
	ExitCode  *int       `json:"exit_code,omitempty"`
	Target    string     `json:"target,omitempty"`
	Output    string     `json:"output"`
}

type State struct {
	Repo      string     `json:"repo"`
	Current   Current    `json:"current"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
	Error     string     `json:"error,omitempty"`
	Latest    *Release   `json:"latest,omitempty"`
	Available []Release  `json:"available"` // mais novas que a instalada, da mais nova para a mais antiga
	UpToDate  bool       `json:"up_to_date"`
	Known     bool       `json:"known"` // a versão instalada foi localizada (commit/data); senão não dá para comparar
	Run       *Run       `json:"run,omitempty"`
}

type Checker struct {
	Repo   string
	RunDir string // /var/lib/quasarlogs-root/update (gravado pelo helper, que é root; o serviço só lê)
	client *http.Client
	api    string // https://api.github.com (trocado nos testes)

	mu        sync.Mutex
	checkedAt time.Time
	releases  []Release
	lastErr   string
}

func New(repo, runDir string) *Checker {
	if strings.TrimSpace(repo) == "" {
		repo = DefaultRepo
	}
	return &Checker{Repo: repo, RunDir: runDir, client: &http.Client{Timeout: 20 * time.Second}, api: "https://api.github.com"}
}

// Start verifica 1 minuto depois de subir e depois a cada 12 horas.
func (c *Checker) Start(ctx context.Context) {
	go func() {
		t := time.NewTimer(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := c.Check(ctx); err != nil {
					log.Printf("atualizações: %v", err)
				}
				t.Reset(12 * time.Hour)
			}
		}
	}()
}

var assetRe = regexp.MustCompile(`^quasarlogs-([0-9A-Za-z_.+-]+)-linux-amd64\.tar\.gz$`)

// Check consulta as Releases do GitHub.
func (c *Checker) Check(ctx context.Context) error {
	rels, err := c.fetch(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.checkedAt = time.Now()
	if err != nil {
		c.lastErr = err.Error()
		return err
	}
	c.lastErr = ""
	c.releases = rels
	return nil
}

func (c *Checker) fetch(ctx context.Context) ([]Release, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("%s/repos/%s/releases?per_page=30", c.api, c.Repo), nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "QuasarLogs/"+buildinfo.Version)
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("não consegui consultar o GitHub (o servidor tem acesso à internet?): %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode == 403 || resp.StatusCode == 429 {
		return nil, errors.New("o GitHub limitou as consultas deste IP por agora; tente de novo mais tarde")
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("o GitHub respondeu %d ao listar as versões de %s", resp.StatusCode, c.Repo)
	}
	var raw []struct {
		TagName     string    `json:"tag_name"`
		Name        string    `json:"name"`
		Body        string    `json:"body"`
		Draft       bool      `json:"draft"`
		PublishedAt time.Time `json:"published_at"`
		HTMLURL     string    `json:"html_url"`
		Assets      []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
			Size int64  `json:"size"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("resposta inesperada do GitHub: %w", err)
	}
	prefix := "https://github.com/" + c.Repo + "/releases/download/"
	var out []Release
	for _, r := range raw {
		if r.Draft {
			continue
		}
		for _, a := range r.Assets {
			m := assetRe.FindStringSubmatch(a.Name)
			if m == nil || !strings.HasPrefix(a.URL, prefix) {
				continue
			}
			rel := Release{Tag: r.TagName, Name: r.Name, Version: m[1], PublishedAt: r.PublishedAt, Notes: strings.TrimSpace(r.Body),
				URL: a.URL, Size: a.Size, Page: r.HTMLURL}
			if strings.HasPrefix(r.TagName, "build-") {
				rel.Commit = strings.TrimPrefix(r.TagName, "build-")
			}
			out = append(out, rel)
			break
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].PublishedAt.After(out[j].PublishedAt) })
	return out, nil
}

func sameCommit(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	n := min(len(a), len(b))
	return n >= 7 && strings.EqualFold(a[:n], b[:n])
}

// State monta o que a tela mostra, a partir da última consulta.
func (c *Checker) State() State {
	c.mu.Lock()
	rels := append([]Release(nil), c.releases...)
	checked, lastErr := c.checkedAt, c.lastErr
	c.mu.Unlock()

	st := State{Repo: c.Repo, Current: Current{Version: buildinfo.Version, Commit: buildinfo.Commit, BuildDate: buildinfo.BuildDate},
		Error: lastErr, Available: []Release{}, Run: c.ReadRun()}
	if !checked.IsZero() {
		st.CheckedAt = &checked
	}
	if len(rels) == 0 {
		return st
	}
	st.Latest = &rels[0]
	built, _ := time.Parse(time.RFC3339, buildinfo.BuildDate)
	// posição da instalada na lista: pelo commit; sem ele, pela data do build
	cur := -1
	for i, r := range rels {
		if sameCommit(r.Commit, buildinfo.Commit) {
			cur = i
			break
		}
	}
	switch {
	case cur >= 0:
		st.Known = true
		st.Available = rels[:cur]
	case !built.IsZero():
		st.Known = true
		for _, r := range rels {
			// a Release sai alguns minutos depois do build (tempo da compilação no GitHub)
			if r.PublishedAt.After(built.Add(30 * time.Minute)) {
				st.Available = append(st.Available, r)
			}
		}
	default:
		st.Available = rels
	}
	st.UpToDate = st.Known && len(st.Available) == 0
	return st
}

// UpdateAvailable diz a versão mais nova disponível ("" = nenhuma ou ainda não consultado).
func (c *Checker) UpdateAvailable() string {
	st := c.State()
	if st.Known && len(st.Available) > 0 {
		r := st.Available[0]
		if r.Commit != "" {
			return r.Version + " (" + r.Commit + ")"
		}
		return r.Version
	}
	return ""
}

// Find devolve a Release com essa tag (da última consulta).
func (c *Checker) Find(tag string) (*Release, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range c.releases {
		if r.Tag == tag {
			rr := r
			return &rr, true
		}
	}
	return nil, false
}

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)

// unitActive diz se a unidade da atualização (quasarlogs-update) ainda está rodando. É a fonte mais confiável:
// os arquivos de andamento podem ter ficado em outra pasta (versão antiga do helper) ou ainda nem existir.
// O resultado vale por 2 s (a tela consulta a cada 2 s e o menu pergunta a cada página).
var unitActive = func() bool {
	unitMu.Lock()
	defer unitMu.Unlock()
	if time.Since(unitAt) > 2*time.Second {
		unitVal = exec.Command("systemctl", "is-active", "--quiet", "quasarlogs-update").Run() == nil
		unitAt = time.Now()
	}
	return unitVal
}

var (
	unitMu  sync.Mutex
	unitAt  time.Time
	unitVal bool
)

// ReadRun lê o andamento da última atualização (arquivos gravados pelo helper em RunDir).
func (c *Checker) ReadRun() *Run {
	active := unitActive()
	started, err := os.ReadFile(filepath.Join(c.RunDir, "inicio"))
	if err != nil {
		if active {
			return &Run{Running: true, Output: "A atualização está em andamento, mas o registro dela ficou na pasta da versão anterior.\nAguarde: o resultado aparece aqui quando ela terminar.\n"}
		}
		return nil
	}
	r := &Run{}
	if t, err := time.Parse(time.RFC3339, strings.TrimSpace(string(started))); err == nil {
		r.StartedAt = &t
	}
	if b, err := os.ReadFile(filepath.Join(c.RunDir, "alvo")); err == nil {
		r.Target = strings.TrimSpace(string(b))
	}
	if b, err := os.ReadFile(filepath.Join(c.RunDir, "resultado")); err == nil {
		if n, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
			r.Finished, r.ExitCode = true, &n
		}
	}
	r.Running = !r.Finished
	// some com a unidade sem gravar resultado (máquina reiniciou no meio): depois de 30 min, dá como encerrada
	if r.Running && r.StartedAt != nil && time.Since(*r.StartedAt) > 30*time.Minute {
		r.Running = false
	}
	if active { // ainda rodando: o resultado gravado é de uma execução anterior
		r.Running, r.Finished, r.ExitCode = true, false, nil
	}
	if b, err := os.ReadFile(filepath.Join(c.RunDir, "saida.log")); err == nil {
		if len(b) > 64<<10 {
			b = b[len(b)-64<<10:]
		}
		r.Output = ansiRe.ReplaceAllString(string(b), "")
	}
	return r
}
