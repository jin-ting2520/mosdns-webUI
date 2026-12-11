package mosdnsconfig

import (
	"strings"
	"testing"
)

const listenConfig = `# mosdns v5 config
log:
  level: info
plugins:
  - tag: udp_server
    type: udp_server
    args:
      entry: main
      listen: ":53"
  - tag: tcp_server
    type: tcp_server
    args:
      entry: main
      listen: ":53"
  - tag: main
    type: sequence
    args: []
`

func TestSetDNSListenPortContent(t *testing.T) {
	content, err := setDNSListenPortContent(listenConfig, 1053)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(content, `listen: :1053`) != 2 {
		t.Fatalf("listen addresses were not rewritten:\n%s", content)
	}
	if !strings.Contains(content, "# mosdns v5 config") {
		t.Fatalf("comment was not preserved:\n%s", content)
	}
	if !strings.Contains(content, "tag: main") {
		t.Fatalf("other plugins were not preserved:\n%s", content)
	}
}

func TestSetDNSListenPortContentRequiresServers(t *testing.T) {
	config := "plugins:\n  - tag: main\n    type: sequence\n    args: []\n"
	if _, err := setDNSListenPortContent(config, 1053); err == nil {
		t.Fatal("config without server plugins was accepted")
	}
}
