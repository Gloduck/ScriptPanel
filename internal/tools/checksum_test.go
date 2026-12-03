package tools

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDownloadChecksumAlgorithms(t *testing.T) {
	const body = "abc"
	for _, tc := range []struct{ name, tag, sum string }{
		{"crc32", "CRC32", "352441c2"},
		{"md5", "MD5", "900150983cd24fb0d6963f7d28e17f72"},
		{"sha1", "SHA1", "a9993e364706816aba3e25717850c26c9cd0d89d"},
		{"sha256", "SHA256", "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"},
		{"sha384", "SHA384", "cb00753f45a35e8bb5a03d699ac65007272c32ab0eded1631a8b605a43ff5bed8086072ba1e7cc2358baeca134c825a7"},
		{"sha512", "SHA512", "ddaf35a193617abacc417349ae20413112e6fa4e89a97ea20a9eeee64b55d39a2192992a274fc1a836ba3c23a3feebbd454d4423643ce80e2a9ac94fa54ca49f"},
		{"sha3_256", "SHA3-256", "3a985da74fe225b2045c172d6bd390bd855f086e3e9d525b46bfe24511431532"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/manifest" {
					fmt.Fprintf(w, "%s (remote.txt) = %s\n", tc.tag, strings.ToUpper(tc.sum))
					return
				}
				fmt.Fprint(w, body)
			}))
			defer server.Close()
			dir := t.TempDir()
			dest := filepath.Join(dir, "local.txt")
			for _, source := range []string{tc.name, tc.name + "Url"} {
				value := tc.sum
				if source != tc.name {
					value = server.URL + "/manifest"
				}
				p := Params{"url": server.URL + "/remote.txt", "destination": dir, "name": "local.txt", "overwrite": true, source: value}
				if _, err := new(Runtime).performDownload(context.Background(), server.Client(), p); err != nil {
					t.Fatal(err)
				}
				if b, err := os.ReadFile(dest); err != nil || string(b) != body {
					t.Fatalf("%s 下载结果 %q，错误 %v", source, b, err)
				}
			}
			for _, params := range []Params{
				{tc.name: tc.sum, tc.name + "Url": server.URL},
				{tc.name: "0000"},
				{tc.name + "Url": "http://example.test"},
			} {
				if _, err := downloadChecksum(params); err == nil {
					t.Errorf("接受了无效的 %s 校验配置", tc.name)
				}
			}
			check, err := downloadChecksum(Params{tc.name: tc.sum})
			if err != nil {
				t.Fatal(err)
			}
			for _, manifest := range []string{tc.sum, tc.sum + " *remote.txt\n"} {
				if got, err := check.matchManifest(strings.NewReader(manifest), "remote.txt"); err != nil || got != tc.sum {
					t.Fatalf("读取 %q 得到 %q, %v", manifest, got, err)
				}
			}
			conflict := tc.sum + "  remote.txt\n" + strings.Repeat("0", len(tc.sum)) + "  remote.txt\n"
			if _, err := check.matchManifest(strings.NewReader(conflict), "remote.txt"); err == nil {
				t.Fatal("未拒绝冲突清单")
			}
		})
	}
}

func TestDownloadRejectsMisspelledChecksumField(t *testing.T) {
	if _, err := downloadChecksum(Params{"sha3-256": strings.Repeat("0", 64)}); err == nil {
		t.Fatal("错误的摘要字段导致校验被忽略")
	}
}
