package mosdnsconfig

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"github.com/managed-dns/controller/internal/mosdnsclient"
	"gopkg.in/yaml.v3"
)

// SetDNSListenPort rewrites the udp_server/tcp_server listen addresses in the
// managed mosdns config and writes it without hot reloading: listener changes
// only take effect after a mosdns restart. The caller is responsible for asking
// the operator/systemd to restart mosdns.
func (s *Service) SetDNSListenPort(ctx context.Context, port int) (mosdnsclient.ConfigWriteResult, error) {
	if port < 1 || port > 65535 {
		return mosdnsclient.ConfigWriteResult{}, errors.New("DNS listen port must be within 1..65535")
	}
	current, err := s.client.ConfigCurrent(ctx)
	if err != nil {
		return mosdnsclient.ConfigWriteResult{}, classify(err)
	}
	content, err := setDNSListenPortContent(current.Content, port)
	if err != nil {
		return mosdnsclient.ConfigWriteResult{}, err
	}
	return s.client.ConfigWrite(ctx, []byte(content))
}

func setDNSListenPortContent(current string, port int) (string, error) {
	var root yaml.Node
	if err := yaml.Unmarshal([]byte(current), &root); err != nil {
		return "", fmt.Errorf("parse mosdns config: %w", err)
	}
	if len(root.Content) == 0 || root.Content[0].Kind != yaml.MappingNode {
		return "", errors.New("mosdns config must be a YAML mapping")
	}
	plugins := yamlMappingValue(root.Content[0], "plugins")
	if plugins == nil || plugins.Kind != yaml.SequenceNode {
		return "", errors.New("mosdns config has no plugins list")
	}
	listen := fmt.Sprintf(":%d", port)
	found := 0
	for _, plugin := range plugins.Content {
		tag := yamlMappingValue(plugin, "tag")
		if tag == nil || (tag.Value != "udp_server" && tag.Value != "tcp_server") {
			continue
		}
		args := yamlMappingValue(plugin, "args")
		if args == nil || args.Kind != yaml.MappingNode {
			continue
		}
		yamlSetMappingValue(args, "listen", listen)
		found++
	}
	if found == 0 {
		return "", errors.New("mosdns config has no udp_server/tcp_server plugins to update")
	}
	var output bytes.Buffer
	encoder := yaml.NewEncoder(&output)
	encoder.SetIndent(2)
	if err := encoder.Encode(&root); err != nil {
		return "", fmt.Errorf("encode mosdns config: %w", err)
	}
	_ = encoder.Close()
	return output.String(), nil
}

func yamlMappingValue(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for index := 0; index+1 < len(node.Content); index += 2 {
		if node.Content[index].Value == key {
			return node.Content[index+1]
		}
	}
	return nil
}

func yamlSetMappingValue(node *yaml.Node, key, value string) {
	for index := 0; index+1 < len(node.Content); index += 2 {
		if node.Content[index].Value == key {
			node.Content[index+1] = &yaml.Node{Kind: yaml.ScalarNode, Value: value}
			return
		}
	}
	node.Content = append(node.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Value: key},
		&yaml.Node{Kind: yaml.ScalarNode, Value: value},
	)
}
