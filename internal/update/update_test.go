package update

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Kallebe-Assis/QuasarLogs/internal/buildinfo"
)

func fakeGitHub(t *testing.T, status int) *httptest.Server {
	rel := func(tag, ver string, at time.Time, repo string) string {
		return fmt.Sprintf(`{"tag_name":%q,"name":"Build","body":"notas %s","draft":false,"published_at":%q,"html_url":"x",
			"assets":[{"name":"quasarlogs-%s-linux-amd64.tar.gz","browser_download_url":"https://github.com/%s/releases/download/%s/quasarlogs-%s-linux-amd64.tar.gz","size":10}]}`,
			tag, tag, at.Format(time.RFC3339), ver, repo, tag, ver)
	}
	base := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	body := "[" + rel("build-ccccccc", "0.2.1", base.Add(48*time.Hour), DefaultRepo) + "," +
		rel("build-bbbbbbb", "0.2.0", base.Add(24*time.Hour), DefaultRepo) + "," +
		rel("build-aaaaaaa", "0.2.0", base, DefaultRepo) + "," +
		rel("build-ddddddd", "9.9.9", base.Add(72*time.Hour), "outro/repo") + // pacote de outro repositório: ignorado
		`,{"tag_name":"rascunho","draft":true,"published_at":"2026-12-20T00:00:00Z","assets":[]}]`
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/"+DefaultRepo+"/releases" {
			t.Errorf("caminho inesperado: %s", r.URL.Path)
		}
		w.WriteHeader(status)
		if status == 200 {
			fmt.Fprint(w, body)
		}
	}))
}

func TestStateByCommitAndDate(t *testing.T) {
	gh := fakeGitHub(t, 200)
	defer gh.Close()
	c := New("", t.TempDir())
	c.api = gh.URL
	if err := c.Check(context.Background()); err != nil {
		t.Fatal(err)
	}

	defer func(v, cm, d string) { buildinfo.Version, buildinfo.Commit, buildinfo.BuildDate = v, cm, d }(buildinfo.Version, buildinfo.Commit, buildinfo.BuildDate)

	// instalada = bbbbbbb → só a ccccccc é nova
	buildinfo.Commit, buildinfo.BuildDate = "bbbbbbb", ""
	st := c.State()
	if !st.Known || st.UpToDate || len(st.Available) != 1 || st.Available[0].Tag != "build-ccccccc" {
		t.Fatalf("por commit: %+v", st)
	}
	if st.Latest == nil || st.Latest.Tag != "build-ccccccc" || st.Latest.Version != "0.2.1" {
		t.Fatalf("mais nova errada: %+v", st.Latest)
	}
	if v := c.UpdateAvailable(); v != "0.2.1 (ccccccc)" {
		t.Fatalf("UpdateAvailable = %q", v)
	}

	// instalada = a mais nova → em dia
	buildinfo.Commit = "ccccccc"
	if st := c.State(); !st.UpToDate || len(st.Available) != 0 || c.UpdateAvailable() != "" {
		t.Fatalf("deveria estar em dia: %+v", st)
	}

	// commit desconhecido (build local), mas com data: compara pela data do build
	buildinfo.Commit, buildinfo.BuildDate = "1234567", "2026-12-11T13:00:00Z"
	if st := c.State(); !st.Known || len(st.Available) != 1 || st.Available[0].Tag != "build-ccccccc" {
		t.Fatalf("por data: %+v", st)
	}

	// sem commit nem data: não dá para comparar
	buildinfo.Commit, buildinfo.BuildDate = "", ""
	if st := c.State(); st.Known || st.UpToDate || c.UpdateAvailable() != "" || len(st.Available) != 3 {
		t.Fatalf("sem referência: %+v", st)
	}

	if _, ok := c.Find("build-bbbbbbb"); !ok {
		t.Fatal("Find não achou a release")
	}
	if _, ok := c.Find("build-ddddddd"); ok {
		t.Fatal("aceitou pacote de outro repositório")
	}
}

func TestCheckErrors(t *testing.T) {
	gh := fakeGitHub(t, 403)
	defer gh.Close()
	c := New("", t.TempDir())
	c.api = gh.URL
	if err := c.Check(context.Background()); err == nil {
		t.Fatal("esperava erro com 403")
	}
	if st := c.State(); st.Error == "" || st.CheckedAt == nil {
		t.Fatalf("erro não aparece no estado: %+v", st)
	}
}

func TestReadRun(t *testing.T) {
	dir := t.TempDir()
	c := New("", dir)
	if c.ReadRun() != nil {
		t.Fatal("sem arquivos deveria ser nil")
	}
	os.MkdirAll(c.RunDir, 0o755)
	os.WriteFile(filepath.Join(c.RunDir, "inicio"), []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o644)
	os.WriteFile(filepath.Join(c.RunDir, "alvo"), []byte("0.2.1 (ccccccc)\n"), 0o644)
	os.WriteFile(filepath.Join(c.RunDir, "saida.log"), []byte("\x1b[32m✔\x1b[0m pacote baixado\n"), 0o644)
	r := c.ReadRun()
	if !r.Running || r.Finished || r.Target != "0.2.1 (ccccccc)" || r.Output != "✔ pacote baixado\n" {
		t.Fatalf("em andamento: %+v", r)
	}
	os.WriteFile(filepath.Join(c.RunDir, "resultado"), []byte("1\n"), 0o644)
	r = c.ReadRun()
	if r.Running || !r.Finished || r.ExitCode == nil || *r.ExitCode != 1 {
		t.Fatalf("terminada: %+v", r)
	}
}
