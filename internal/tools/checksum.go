package tools

import (
	"bufio"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"hash/crc32"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/crypto/sha3"
)

type checksumAlgorithm struct {
	key, label string
	newHash    func() hash.Hash
}

var checksumAlgorithms = []checksumAlgorithm{
	{"crc32", "CRC32", func() hash.Hash { return crc32.NewIEEE() }},
	{"md5", "MD5", md5.New},
	{"sha1", "SHA-1", sha1.New},
	{"sha256", "SHA-256", sha256.New},
	{"sha384", "SHA-384", sha512.New384},
	{"sha512", "SHA-512", sha512.New},
	{"sha3_256", "SHA3-256", sha3.New256},
}

type checksum struct {
	label    string
	digest   hash.Hash
	expected string
	manifest *url.URL
}

// 容易误拼的摘要字段不能退化为未经校验的下载。其他普通参数沿用工具原有处理方式。
var checksumField = regexp.MustCompile(`(?i)^(sha|md|crc)[-_]?[0-9]`)

func downloadChecksum(p Params) (*checksum, error) {
	for key := range p {
		if checksumField.MatchString(key) && !slices.ContainsFunc(checksumAlgorithms, func(alg checksumAlgorithm) bool {
			return key == alg.key || key == alg.key+"Url"
		}) {
			return nil, fmt.Errorf("unknown download checksum parameter %q", key)
		}
	}
	var check *checksum
	for _, alg := range checksumAlgorithms {
		for _, key := range []string{alg.key, alg.key + "Url"} {
			if p[key] == nil {
				continue
			}
			if check != nil {
				return nil, errors.New("specify at most one checksum or checksum manifest URL")
			}
			value, err := paramText(p, key)
			if err != nil {
				return nil, err
			}
			check = &checksum{label: alg.label, digest: alg.newHash()}
			if key == alg.key {
				check.expected, err = check.parseHex(value)
			} else {
				check.manifest, err = webURL(value, true)
			}
			if err != nil {
				return nil, err
			}
		}
	}
	return check, nil
}

func (c *checksum) parseHex(s string) (string, error) {
	if len(s) != c.digest.Size()*2 {
		return "", fmt.Errorf("invalid %s digest length", c.label)
	}
	if _, err := hex.DecodeString(s); err != nil {
		return "", fmt.Errorf("invalid hexadecimal %s digest", c.label)
	}
	return strings.ToLower(s), nil
}

func (c *checksum) matchManifest(input io.Reader, remote string) (string, error) {
	// 接受纯摘要或带文件名的 GNU/BSD 清单，匹配远端原名而非用户指定的本地名称。
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), 1024*1024)
	count := 0
	var bare, matched string
	for scanner.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(scanner.Text(), "\uFEFF"))
		if line == "" {
			continue
		}
		count++
		if d, err := c.parseHex(line); err == nil {
			bare = d
			continue
		}
		var file, sum string
		tag, rest, tagged := strings.Cut(line, " (")
		if tagged && strings.EqualFold(strings.ReplaceAll(tag, "-", ""), strings.ReplaceAll(c.label, "-", "")) {
			at := strings.LastIndex(rest, ") = ")
			if at < 0 {
				continue
			}
			file, sum = rest[:at], rest[at+4:]
		} else {
			at := strings.IndexAny(line, " \t")
			if at < 0 {
				continue
			}
			sum = line[:at]
			file = strings.TrimPrefix(strings.TrimLeft(line[at:], " \t"), "*")
		}
		file = file[strings.LastIndexAny(file, "/\\")+1:]
		if file != remote || remote == "" {
			continue
		}
		d, err := c.parseHex(sum)
		if err != nil {
			return "", err
		}
		if matched != "" && d != matched {
			return "", fmt.Errorf("conflicting checksums for %q in the manifest", remote)
		}
		matched = d
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	if count == 1 && bare != "" {
		return bare, nil
	}
	if matched == "" {
		return "", fmt.Errorf("checksum manifest has no entry for %q", remote)
	}
	return matched, nil
}
