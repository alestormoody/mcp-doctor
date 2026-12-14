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
	lookSkipped
	lookStoreAlias
)

func lookPath(env Env, name, pathList, pathext string) (string, lookResult) {
	if hasSep(env.GOOS, name) {
		return lookExplicit(env, name, pathext)
	}
	if pathList == "" {
		return "", lookNotFound
	}
	var firstNonExecutable string
	relative := false
	skipped := false
	for _, dir := range splitPathList(env.GOOS, pathList) {
		if dir == "" || !isAbs(env.GOOS, dir) || strings.Contains(dir, "${") {
			relative = true
			continue
		}
		for _, candidate := range searchCandidates(env.GOOS, joinPath(env.GOOS, dir, name), pathext) {
			result := inspectPath(env, candidate)
			switch result {
			case lookFound:
				return candidate, lookFound
			case lookStoreAlias:
				return candidate, lookStoreAlias
			case lookNotExecutable:
				if firstNonExecutable == "" {
					firstNonExecutable = candidate
				}
			case lookSkipped:
				skipped = true
			case lookNotFound, lookBrokenLink, lookRelativeOnly:
			}
		}
	}
	if relative {
		return "", lookRelativeOnly
	}
	if skipped {
		return "", lookSkipped
	}
	if firstNonExecutable != "" {
		return firstNonExecutable, lookNotExecutable
	}
	return "", lookNotFound
}

func lookExplicit(env Env, name, pathext string) (string, lookResult) {
	result := inspectPath(env, name)
	if env.GOOS != "windows" || result == lookFound || result == lookSkipped || result == lookStoreAlias || hasExtension(name) {
		return name, result
	}
	firstNonExecutable := ""
	if result == lookNotExecutable {
		firstNonExecutable = name
	}
	for _, ext := range pathExts(pathext) {
		candidate := name + ext
		candidateResult := inspectPath(env, candidate)
		if candidateResult == lookFound || candidateResult == lookSkipped || candidateResult == lookStoreAlias {
			return candidate, candidateResult
		}
		if candidateResult == lookNotExecutable && firstNonExecutable == "" {
			firstNonExecutable = candidate
		}
	}
	if firstNonExecutable != "" {
		return firstNonExecutable, lookNotExecutable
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
	if env.GOOS == "windows" && isNetworkPath(path) {
		return lookSkipped
	}
	info, err := env.Stat(path)
	if err == nil {
		if env.GOOS == "windows" && isWindowsStoreAlias(path) && !info.Mode().IsRegular() && !info.IsDir() {
			return lookStoreAlias
		}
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

func splitPathList(goos, value string) []string {
	if goos != "windows" {
		return strings.Split(value, ":")
	}
	var out []string
	start, quoted := 0, false
	for i := 0; i < len(value); i++ {
		switch value[i] {
		case '"':
			quoted = !quoted
		case ';':
			if !quoted {
				out = append(out, strings.ReplaceAll(value[start:i], `"`, ""))
				start = i + 1
			}
		}
	}
	return append(out, strings.ReplaceAll(value[start:], `"`, ""))
}

func isNetworkPath(path string) bool {
	normalized := strings.ReplaceAll(path, "/", `\`)
	lower := strings.ToLower(normalized)
	if strings.HasPrefix(lower, `\\?\unc\`) {
		return true
	}
	if strings.HasPrefix(lower, `\\?\`) && len(normalized) >= 7 && normalized[5] == ':' && normalized[6] == '\\' {
		return false
	}
	return strings.HasPrefix(normalized, `\\`)
}

func isWindowsStoreAlias(path string) bool {
	path = strings.ToLower(strings.ReplaceAll(path, "/", `\`))
	return strings.Contains(path, `\microsoft\windowsapps\`)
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
