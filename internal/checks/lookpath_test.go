package checks

import (
	"io/fs"
	"runtime"
	"testing"
)

func TestLookPath(t *testing.T) {
	cases := []struct {
		name, goos, command, path, pathext string
		files                              map[string]string
		wantPath                           string
		wantResult                         lookResult
	}{
		{"linux found", "linux", "npx", "/a:/b", "", map[string]string{"/b/npx": "exe"}, "/b/npx", lookFound},
		{"linux skips non executable", "linux", "npx", "/a:/b", "", map[string]string{"/a/npx": "file", "/b/npx": "exe"}, "/b/npx", lookFound},
		{"linux non executable", "linux", "npx", "/a", "", map[string]string{"/a/npx": "file"}, "/a/npx", lookNotExecutable},
		{"linux directory", "linux", "npx", "/a", "", map[string]string{"/a/npx": "dir"}, "/a/npx", lookNotExecutable},
		{"linux relative path", "linux", "npx", "rel:/b", "", nil, "", lookRelativeOnly},
		{"linux relative path beats non executable", "linux", "npx", "/a:rel", "", map[string]string{"/a/npx": "file"}, "", lookRelativeOnly},
		{"linux variable path is uncertain", "linux", "npx", "/opt/${TOOL_DIR}/bin", "", nil, "", lookRelativeOnly},
		{"linux empty entry", "linux", "npx", ":/b", "", nil, "", lookRelativeOnly},
		{"linux ignores relative entry", "linux", "npx", "rel:/b", "", map[string]string{"rel/npx": "exe"}, "", lookRelativeOnly},
		{"linux not found", "linux", "npx", "/b", "", nil, "", lookNotFound},
		{"linux empty path", "linux", "npx", "", "", nil, "", lookNotFound},
		{"linux explicit found", "linux", "/opt/x", "/ignored", "", map[string]string{"/opt/x": "exe"}, "/opt/x", lookFound},
		{"linux explicit broken", "linux", "/opt/x", "", "", map[string]string{"/opt/x": "broken"}, "/opt/x", lookBrokenLink},
		{"linux explicit absent", "linux", "/opt/x", "", "", nil, "/opt/x", lookNotFound},
		{"linux explicit not executable", "linux", "/opt/x", "", "", map[string]string{"/opt/x": "file"}, "/opt/x", lookNotExecutable},
		{"darwin found", "darwin", "tool", "/a", "", map[string]string{"/a/tool": "exe"}, "/a/tool", lookFound},
		{"darwin relative path", "darwin", "tool", "rel", "", nil, "", lookRelativeOnly},
		{"windows default pathext", "windows", "npx", `C:\n;D:\m`, "", map[string]string{`C:\n\npx.cmd`: "file"}, `C:\n\npx.cmd`, lookFound},
		{"windows mixed case pathext", "windows", "tool", `C:\n`, ".EXE;.Cmd", map[string]string{`C:\n\tool.cmd`: "file"}, `C:\n\tool.cmd`, lookFound},
		{"windows skips empty extensions", "windows", "tool", `C:\n`, ";;.exe", map[string]string{`C:\n\tool.exe`: "file"}, `C:\n\tool.exe`, lookFound},
		{"windows extension gains dot", "windows", "tool", `C:\n`, "exe", map[string]string{`C:\n\tool.exe`: "file"}, `C:\n\tool.exe`, lookFound},
		{"windows existing extension first", "windows", "tool.exe", `C:\n`, ".cmd", map[string]string{`C:\n\tool.exe`: "file", `C:\n\tool.exe.cmd`: "file"}, `C:\n\tool.exe`, lookFound},
		{"windows existing extension plus pathext", "windows", "tool.exe", `C:\n`, ".cmd", map[string]string{`C:\n\tool.exe.cmd`: "file"}, `C:\n\tool.exe.cmd`, lookFound},
		{"windows quoted path with semicolon", "windows", "tool", `"C:\Program Files;Tools";D:\m`, ".exe", map[string]string{`C:\Program Files;Tools\tool.exe`: "file"}, `C:\Program Files;Tools\tool.exe`, lookFound},
		{"windows store alias beats later executable", "windows", "python", `C:\Users\u\Microsoft\WindowsApps;C:\Python`, ".exe", map[string]string{`C:\Users\u\Microsoft\WindowsApps\python.exe`: "alias", `C:\Python\python.exe`: "file"}, `C:\Users\u\Microsoft\WindowsApps\python.exe`, lookStoreAlias},
		{"windows directory in WindowsApps does not shadow executable", "windows", "tool", `C:\Users\u\Microsoft\WindowsApps;C:\Tools`, ".exe", map[string]string{`C:\Users\u\Microsoft\WindowsApps\tool.exe`: "dir", `C:\Tools\tool.exe`: "file"}, `C:\Tools\tool.exe`, lookFound},
		{"windows WindowsApps directory is not an alias", "windows", "python", `C:\Users\u\Microsoft\WindowsApps`, ".exe", map[string]string{`C:\Users\u\Microsoft\WindowsApps\python.exe`: "dir"}, `C:\Users\u\Microsoft\WindowsApps\python.exe`, lookNotExecutable},
		{"windows explicit ignores pathext", "windows", `C:\x\tool.exe`, "", ".cmd", map[string]string{`C:\x\tool.exe`: "file"}, `C:\x\tool.exe`, lookFound},
		{"windows extended local path", "windows", `\\?\C:\x\tool.exe`, "", ".cmd", map[string]string{`\\?\C:\x\tool.exe`: "file"}, `\\?\C:\x\tool.exe`, lookFound},
		{"windows explicit adds pathext", "windows", `C:\x\tool`, "", ".bat", map[string]string{`C:\x\tool.bat`: "file"}, `C:\x\tool.bat`, lookFound},
		{"windows explicit skips directory candidate", "windows", `C:\x\tool`, "", ".com;.exe", map[string]string{`C:\x\tool.com`: "dir", `C:\x\tool.exe`: "file"}, `C:\x\tool.exe`, lookFound},
		{"windows explicit directory", "windows", `C:\x\dir`, "", "", map[string]string{`C:\x\dir`: "dir"}, `C:\x\dir`, lookNotExecutable},
		{"windows relative path", "windows", "tool", `rel;C:\n`, "", nil, "", lookRelativeOnly},
		{"windows drive relative path", "windows", "tool", `C:x`, "", nil, "", lookRelativeOnly},
		{"windows forward slash absolute", "windows", "tool", "C:/n", ".exe", map[string]string{`C:/n\tool.exe`: "file"}, `C:/n\tool.exe`, lookFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotPath, gotResult := lookPath(fakeEnv(tc.goos, nil, tc.files), tc.command, tc.path, tc.pathext)
			if gotPath != tc.wantPath || gotResult != tc.wantResult {
				t.Errorf("lookPath(%q, %q, %q) = %q, %v; want %q, %v", tc.command, tc.path, tc.pathext, gotPath, gotResult, tc.wantPath, tc.wantResult)
			}
		})
	}
}

func TestLookPathSkipsNetworkPaths(t *testing.T) {
	env := Env{GOOS: "windows", Stat: func(string) (fs.FileInfo, error) {
		panic("Stat called for a network path")
	}, Lstat: func(string) (fs.FileInfo, error) {
		panic("Lstat called for a network path")
	}}
	for _, tc := range []struct {
		name, command, path string
	}{
		{"explicit UNC", `\\server\share\tool.exe`, ""},
		{"UNC PATH", "tool", `\\server\share`},
		{"forward slash UNC PATH", "tool", `//server/share`},
		{"extended UNC", `\\?\UNC\server\share\tool.exe`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, result := lookPath(env, tc.command, tc.path, ".exe"); result != lookSkipped {
				t.Fatalf("lookPath result = %v, want skipped", result)
			}
		})
	}
}

func TestIsAbs(t *testing.T) {
	for _, tc := range []struct {
		goos, path string
		want       bool
	}{
		{"linux", "/x", true}, {"darwin", "/x", true}, {"linux", "x", false},
		{"windows", `C:\x`, true}, {"windows", "C:/x", true}, {"windows", `\\server\share`, true}, {"windows", "//server/share", true},
		{"windows", `C:x`, false}, {"windows", `\x`, false}, {"windows", "x", false},
	} {
		if got := isAbs(tc.goos, tc.path); got != tc.want {
			t.Errorf("isAbs(%q, %q) = %v, want %v", tc.goos, tc.path, got, tc.want)
		}
	}
}

func TestJoinPath(t *testing.T) {
	for _, tc := range []struct{ goos, dir, name, want string }{
		{"linux", "/a", "tool", "/a/tool"}, {"linux", "/a/", "tool", "/a/tool"},
		{"windows", `C:\a`, "tool", `C:\a\tool`}, {"windows", `C:\a\`, "tool", `C:\a\tool`},
		{"windows", "C:/a/", "tool", "C:/a/tool"},
	} {
		if got := joinPath(tc.goos, tc.dir, tc.name); got != tc.want {
			t.Errorf("joinPath(%q, %q, %q) = %q, want %q", tc.goos, tc.dir, tc.name, got, tc.want)
		}
	}
}

func TestHasSep(t *testing.T) {
	for _, tc := range []struct {
		goos, name string
		want       bool
	}{
		{"linux", "a/b", true}, {"linux", `a\b`, false}, {"linux", "a:b", false},
		{"windows", "a/b", true}, {"windows", `a\b`, true}, {"windows", "C:x", true}, {"windows", "tool", false},
	} {
		if got := hasSep(tc.goos, tc.name); got != tc.want {
			t.Errorf("hasSep(%q, %q) = %v, want %v", tc.goos, tc.name, got, tc.want)
		}
	}
}

func TestBaseName(t *testing.T) {
	for _, tc := range []struct{ goos, path, want string }{
		{"windows", `C:\n\NPX.CMD`, "npx"}, {"linux", "/usr/bin/Python3", "python3"}, {"linux", "/x/tool.exe", "tool.exe"},
	} {
		if got := baseName(tc.goos, tc.path); got != tc.want {
			t.Errorf("baseName(%q, %q) = %q, want %q", tc.goos, tc.path, got, tc.want)
		}
	}
}

func TestPathExts(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  []string
	}{
		{"", []string{".com", ".exe", ".bat", ".cmd"}},
		{".EXE;.Cmd", []string{".exe", ".cmd"}},
		{";;exe;.BAT;", []string{".exe", ".bat"}},
	} {
		got := pathExts(tc.value)
		if len(got) != len(tc.want) {
			t.Errorf("pathExts(%q) = %v, want %v", tc.value, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("pathExts(%q) = %v, want %v", tc.value, got, tc.want)
			}
		}
	}
}

func TestLookPathRealFS(t *testing.T) {
	dir := tempTree(t)
	tool := mkTool(t, dir, "mcpd-fake-tool", true)
	got, result := lookPath(realEnv(t, nil), "mcpd-fake-tool", dir, "")
	if got != tool || result != lookFound {
		t.Fatalf("executable: got %q, %v; want %q, found", got, result, tool)
	}
	if runtime.GOOS == "windows" {
		return
	}
	nonexec := mkTool(t, dir, "mcpd-nonexec-tool", false)
	got, result = lookPath(realEnv(t, nil), "mcpd-nonexec-tool", dir, "")
	if got != nonexec || result != lookNotExecutable {
		t.Errorf("non-executable: got %q, %v; want %q, not executable", got, result, nonexec)
	}
}
