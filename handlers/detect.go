package handlers

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

var excludeExts = map[string]bool{
	".bash": true, ".py": true, ".conf": true,
	".json": true, ".yaml": true, ".yml": true, ".txt": true,
	".log": true, ".md": true, ".pid": true, ".tmp": true,
	".ini": true, ".cfg": true, ".xml": true, ".html": true,
	".css": true, ".js": true, ".png": true, ".jpg": true,
	".ico": true, ".svg": true, ".gz": true, ".zip": true,
	".tar": true, ".xz": true, ".bz2": true, ".7z": true,
	".deb": true, ".rpm": true,
}

var excludeNames = map[string]bool{
	"find": true, "xargs": true, "grep": true, "ls": true,
	"cat": true, "chmod": true, "chown": true, "mkdir": true,
	"rm": true, "cp": true, "mv": true, "echo": true,
	"bash": true, "sh": true, "env": true, "test": true,
}

type detectResult struct {
	WorkDir    string
	Binary     string
	Note       string
	Confidence string
}

func combinedDetect(sandboxPath string, before time.Time) detectResult {
	binary := findBinaryInDir(sandboxPath)
	if binary == "" {
		return detectResult{WorkDir: sandboxPath, Note: "应用目录内未检测到可执行文件，请填写启动命令", Confidence: "none"}
	}
	return detectResult{WorkDir: sandboxPath, Binary: binary, Note: "检测到应用目录内的可执行文件：" + binary, Confidence: "local"}
}

func findBinaryInDir(dir string) string {
	var found string
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(dir, path)
		depth := len(strings.Split(rel, string(os.PathSeparator)))
		if depth > 3 {
			return nil
		}
		i, e := d.Info()
		if e != nil {
			return nil
		}
		if i.Mode()&0111 != 0 && i.Size() > 100 {
			base := filepath.Base(path)
			if excludeNames[base] || excludeExts[filepath.Ext(base)] {
				return nil
			}
			found = rel
			return fs.SkipDir
		}
		return nil
	})
	if found == "" {
		return ""
	}
	value := "./" + filepath.ToSlash(found)
	if runtime.GOOS == "windows" {
		return "\"" + strings.ReplaceAll(value, "\"", "") + "\""
	}
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}
