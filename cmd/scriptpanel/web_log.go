package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"time"
)

// 从末尾向前找换行符，随后直接复制数据，可处理很长的单行日志。
func webTailOffset(f *os.File, end int64) (int64, error) {
	var buf [8192]byte
	lines := 0
	for pos := end; pos > 0; {
		n := int(min(pos, int64(len(buf))))
		pos -= int64(n)
		if _, err := f.ReadAt(buf[:n], pos); err != nil {
			return 0, err
		}
		for n > 0 {
			i := bytes.LastIndexByte(buf[:n], '\n')
			if i < 0 {
				break
			}
			if pos+int64(i)+1 != end {
				lines++
				if lines == 50 {
					return pos + int64(i) + 1, nil
				}
			}
			n = i
		}
	}
	return 0, nil
}

func showWebLog(ctx context.Context, path string, follow bool, out io.Writer) error {
	var f *os.File
	defer func() {
		if f != nil {
			f.Close()
		}
	}()
	for {
		if f == nil {
			file, err := os.Open(path)
			if err == nil {
				f = file
				end, err := f.Seek(0, io.SeekEnd)
				if err != nil {
					return err
				}
				pos, err := webTailOffset(f, end)
				if err != nil {
					return err
				}
				if _, err := f.Seek(pos, io.SeekStart); err != nil {
					return err
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		if f != nil {
			if _, err := io.Copy(out, f); err != nil {
				return err
			}
		}
		if !follow {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(webPoll):
		}
	}
}
