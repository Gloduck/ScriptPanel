// Package testutil provides fixtures for ScriptPanel tests.
package testutil

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
)

type ArchiveFile struct {
	Name string
	Body string
	Type byte
}

// GitHubArchive 模拟 GitHub 源码包中的全局 PAX 提交信息和顶层目录。
func GitHubArchive(files ...ArchiveFile) string {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{
		Name: "pax_global_header", Typeflag: tar.TypeXGlobalHeader,
		PAXRecords: map[string]string{"comment": "0123456789abcdef0123456789abcdef01234567"},
	}); err != nil {
		panic(err)
	}
	const root = "owner-project-snapshot/"
	if err := tw.WriteHeader(&tar.Header{Name: root, Typeflag: tar.TypeDir, Mode: 0755}); err != nil {
		panic(err)
	}
	for _, file := range files {
		h := &tar.Header{Name: root + file.Name, Typeflag: file.Type, Mode: 0644, Size: int64(len(file.Body))}
		if err := tw.WriteHeader(h); err != nil {
			panic(err)
		}
		if _, err := tw.Write([]byte(file.Body)); err != nil {
			panic(err)
		}
	}
	if err := tw.Close(); err != nil {
		panic(err)
	}
	if err := gz.Close(); err != nil {
		panic(err)
	}
	return buf.String()
}
