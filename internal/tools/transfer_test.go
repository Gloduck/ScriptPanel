package tools

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func TestDownloadUsesRemoteNameForChecksumAndPreservesExistingFile(t *testing.T) {
	const body = "verified contents"
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/alias":
			http.Redirect(w, r, "/asset", http.StatusFound)
		case "/asset":
			w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''actual%20name.txt")
			fmt.Fprint(w, body)
		case "/manifest":
			fmt.Fprintf(w, "%064d  other.txt\n%s *actual name.txt\n", 0, sum)
		case "/slow":
			<-r.Context().Done()
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	dest := filepath.Join(dir, "local.txt")
	p := map[string]any{"url": server.URL + "/alias", "name": "local.txt", "destination": dir, "overwrite": true, "sha256Url": server.URL + "/manifest"}
	runner := new(Runtime)
	if _, err := runner.performDownload(context.Background(), server.Client(), p); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dest)
	if err != nil || string(got) != body {
		t.Fatalf("got %q, %v", got, err)
	}
	if err = os.WriteFile(dest, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	p["sha256Url"] = server.URL + "/slow"
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err = runner.performDownload(ctx, server.Client(), p); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v, want deadline", err)
	}
	got, err = os.ReadFile(dest)
	if err != nil || string(got) != "existing" {
		t.Fatalf("got %q, %v", got, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || len(runner.temporary) != 0 {
		t.Fatalf("entries=%v tracked=%v err=%v", entries, runner.temporary, err)
	}
}

func TestTarForwardLinksAndExecutableMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("符号链接权限和执行位依赖 Unix")
	}
	root := t.TempDir()
	archive := filepath.Join(root, "links.tar")
	dest := filepath.Join(root, "dest")
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(f)
	for _, h := range []tar.Header{
		{Name: "package/alias", Typeflag: tar.TypeSymlink, Linkname: "bin/tool"},
		{Name: "package/same", Typeflag: tar.TypeLink, Linkname: "package/bin/tool"},
		{Name: "package/bin/tool", Typeflag: tar.TypeReg, Mode: 0755, Size: 4},
	} {
		if err = tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Size > 0 {
			if _, err = tw.Write([]byte("test")); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err = tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = archiveTool(context.Background(), "extractArchive", map[string]any{"path": archive, "destination": dest, "stripRoot": true})
	if err != nil {
		t.Fatal(err)
	}
	alias, err := os.Readlink(filepath.Join(dest, "alias"))
	if err != nil || alias != "bin/tool" {
		t.Fatalf("alias=%q err=%v", alias, err)
	}
	tool, err := os.Stat(filepath.Join(dest, "bin", "tool"))
	if err != nil {
		t.Fatal(err)
	}
	hard, err := os.Stat(filepath.Join(dest, "same"))
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(tool, hard) || tool.Mode().Perm() != 0755 {
		t.Fatalf("hardlink=%v mode=%v", os.SameFile(tool, hard), tool.Mode())
	}
}

func TestConcurrentArchiveUpdatesKeepEveryMember(t *testing.T) {
	root := t.TempDir()
	archive := filepath.Join(root, "index.zip")
	ctx := context.Background()
	if _, err := archiveTool(ctx, "createArchive", map[string]any{"path": archive, "entries": []any{}}); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "content")
	if err := os.WriteFile(file, []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	const writers = 5
	results := make(chan error, writers)
	for i := 0; i < writers; i++ {
		go func(i int) {
			_, err := archiveTool(ctx, "writeArchiveEntries", map[string]any{"path": archive, "entries": []any{map[string]any{"source": file, "name": fmt.Sprintf("%d.txt", i)}}})
			results <- err
		}(i)
	}
	for i := 0; i < writers; i++ {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	output, err := archiveTool(ctx, "listArchive", map[string]any{"path": archive})
	if err != nil {
		t.Fatal(err)
	}
	if got := len(output.(map[string]any)["entries"].([]any)); got != writers {
		t.Fatalf("entries=%d want %d", got, writers)
	}
}

func TestArchivePathBoundaries(t *testing.T) {
	for _, s := range []string{"/outside", "../outside", "C:/outside", "..\\outside"} {
		if _, err := archiveName(s, false); err == nil {
			t.Errorf("accepted member %q", s)
		}
	}
	root := t.TempDir()
	nodes := map[string]extractNode{"nested": {kind: archiveDir}, "alias": {kind: archiveSym, target: "."}}
	for _, tc := range []struct {
		base, target string
		valid        bool
	}{
		{"nested", "../alias", true},
		{".", "alias/..", false},
		{"nested", "../../outside", false},
	} {
		hops := 0
		_, err := resolveTarget(nodes, root, tc.base, tc.target, &hops)
		if (err == nil) != tc.valid {
			t.Errorf("%q / %q valid=%v err=%v", tc.base, tc.target, tc.valid, err)
		}
	}
}

func TestDownloadReportsLiveBytesBeforeChecksum(t *testing.T) {
	const payload = "abcdef"
	for _, tc := range []struct {
		name    string
		total   int64
		badHash bool
	}{
		{"known", 6, false}, {"unknown", -1, false}, {"checksum-failure", 6, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			firstReported := make(chan struct{})
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.total >= 0 {
					w.Header().Set("Content-Length", "6")
				}
				fmt.Fprint(w, payload[:2])
				w.(http.Flusher).Flush()
				// 后半段只有收到前半段的进度事件后才发送。
				select {
				case <-firstReported:
				case <-r.Context().Done():
					return
				}
				fmt.Fprint(w, payload[2:])
			}))
			defer server.Close()
			var samples [][2]int64
			runner := &Runtime{OnDownloadProgress: func(done, total int64) {
				samples = append(samples, [2]int64{done, total})
				if done == 2 {
					close(firstReported)
				}
			}}
			sum := fmt.Sprintf("%x", sha256.Sum256([]byte(payload)))
			if tc.badHash {
				sum = fmt.Sprintf("%064d", 0)
			}
			p := Params{"url": server.URL + "/artifact", "sha256": sum}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			out, err := runner.performDownload(ctx, server.Client(), p)
			if (err != nil) != tc.badHash || ctx.Err() != nil {
				t.Fatalf("output=%v err=%v", out, err)
			}
			want := [][2]int64{{0, tc.total}, {2, tc.total}, {6, tc.total}}
			if !slices.Equal(samples, want) {
				t.Fatalf("events=%v want %v", samples, want)
			}
			if tc.badHash {
				if out != nil || len(runner.temporary) != 0 {
					t.Fatalf("checksum failure committed %v", out)
				}
				return
			}
			directory := out.(Params)["tempDirectory"].(string)
			if err := runner.CleanupSuccess(); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(directory); !os.IsNotExist(err) {
				t.Fatalf("temporary directory remains: %v", err)
			}
		})
	}
}

func TestDownloadProgressThrottlesBursts(t *testing.T) {
	count := 0
	p := downloadProgress{total: 1000, emit: func(int64, int64) { count++ }}
	for i := 0; i < 1000; i++ {
		if _, err := p.Write([]byte{0}); err != nil {
			t.Fatal(err)
		}
	}
	if p.done != 1000 || count >= 1000 {
		t.Fatalf("count=%d bytes=%d", count, p.done)
	}
	p.last = time.Now().Add(-time.Second)
	p.Write([]byte{0})
	if p.reported != 1001 {
		t.Fatalf("latest bytes=%d", p.reported)
	}
}

func TestDownloadProgressOfEmptyOrInterruptedTransfer(t *testing.T) {
	for _, tc := range []struct {
		name   string
		total  int64
		reader io.Reader
		err    error
		want   [][2]int64
	}{
		{"empty", 0, strings.NewReader(""), nil, [][2]int64{{0, 0}}},
		{"short", 20, io.MultiReader(strings.NewReader("part"), iotest.ErrReader(io.ErrUnexpectedEOF)), io.ErrUnexpectedEOF, [][2]int64{{0, 20}, {4, 20}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got [][2]int64
			err := copyDownload(io.Discard, tc.reader, tc.total, func(done, total int64) { got = append(got, [2]int64{done, total}) })
			if !errors.Is(err, tc.err) || !slices.Equal(got, tc.want) {
				t.Fatalf("got %v, %v; want %v, %v", got, err, tc.want, tc.err)
			}
		})
	}
}
