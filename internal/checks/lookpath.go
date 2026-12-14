package checks

import (
	"errors"
	"io/fs"
	"strings"
)

type lookResult int

const (
	lookFound lookResult = iota
	lookNotFound
	lookBrokenLink
	lookNotExecutable
	lookRelativeOnly
)

func lookPath(env Env, name, pathList, pathext string) (string, lookResult) {
	if hasSep(env.GOOS, name) {
		return lookExplicit(env, name, pathext)
	}
	if pathList == "" {
		return "", lookNotFound
	}
	separator := ":"
	if env.GOOS == "windows" {
		separator = ";"
	}
	var firstNonExecutable string
	relative := false
	for _, dir := range strings.Split(pathList, separator) {
		if dir == "" || !isAbs(env.GOOS, dir) {
			relative = true
			continue
		}
		for _, candidate := range searchCandidates(env.GOOS, joinPath(env.GOOS, dir, name), pathext) {
			result := inspectPath(env, candidate)
			switch result {
			case lookFound:
				return candidate, lookFound
			case lookNotExecutable:
				if firstNonExecutable == "" {
					firstNonExecutable = candidate
				}
			case lookNotFound, lookBrokenLink, lookRelativeOnly:
			}
		}
	}
	if firstNonExecutable != "" {
		return firstNonExecutable, lookNotExecutable
	}
	if relative {
		return "", lookRelativeOnly
	}
	return "", lookNotFound
}

func lookExplicit(env Env, name, pathext string) (string, lookResult) {
	result := inspectPath(env, name)
	if env.GOOS != "windows" || result == lookFound || result == lookNotExecutable || hasExtension(name) {
		return name, result
	}
	for _, ext := range pathExts(pathext) {
		candidate := name + ext
		candidateResult := inspectPath(env, candidate)
		if candidateResult == lookFound || candidateResult == lookNotExecutable {
			return candidate, candidateResult
		}
	}
	return name, result
}

func searchCandidates(goos, path, pathext string) []string {
	if goos != "windows" {
		return []string{path}
	}
	candidates := make([]string, 0, len(pathExts(pathext))+1)
	if hasExtension(path) {
		candidates = append(candidates, path)
	}
	for _, ext := range pathExts(pathext) {
		candidates = append(candidates, path+ext)
	}
	return candidates
}

func inspectPath(env Env, path string) lookResult {
	info, err := env.Stat(path)
	if err == nil {
		if !info.Mode().IsRegular() || env.GOOS != "windows" && !env.Executable(path) {
			return lookNotExecutable
		}
		return lookFound
	}
	if errors.Is(err, fs.ErrNotExist) {
		if _, lerr := env.Lstat(path); lerr == nil {
			return lookBrokenLink
		}
	}
	return lookNotFound
}

func isAbs(goos, path string) bool {
	if goos != "windows" {
		return strings.HasPrefix(path, "/")
	}
	if strings.HasPrefix(path, `\\`) || strings.HasPrefix(path, "//") {
		return true
	}
	return len(path) >= 3 && path[1] == ':' && (path[2] == '\\' || path[2] == '/')
}

func joinPath(goos, dir, name string) string {
	if dir == "" {
		return name
	}
	if strings.HasSuffix(dir, "/") || goos == "windows" && strings.HasSuffix(dir, `\`) {
		return dir + name
	}
	if goos == "windows" {
		return dir + `\` + name
	}
	return dir + "/" + name
}

func hasSep(goos, name string) bool {
	return strings.Contains(name, "/") || goos == "windows" && strings.ContainsAny(name, `\:`)
}

func baseName(goos, path string) string {
	separator := "/"
	if goos == "windows" {
		separator = `/\`
	}
	if i := strings.LastIndexAny(path, separator); i >= 0 {
		path = path[i+1:]
	}
	path = strings.ToLower(path)
	if goos == "windows" {
		for _, ext := range pathExts("") {
			if strings.HasSuffix(path, ext) {
				return strings.TrimSuffix(path, ext)
			}
		}
	}
	return path
}

func pathExts(value string) []string {
	if value == "" {
		return []string{".com", ".exe", ".bat", ".cmd"}
	}
	var extensions []string
	for _, ext := range strings.Split(value, ";") {
		ext = strings.ToLower(strings.TrimSpace(ext))
		if ext == "" {
			continue
		}
		if !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}
		extensions = append(extensions, ext)
	}
	return extensions
}

func hasExtension(path string) bool {
	base := path
	if i := strings.LastIndexAny(base, `/\`); i >= 0 {
		base = base[i+1:]
	}
	return strings.Contains(base, ".")
}
