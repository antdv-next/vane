package agentclient

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
)

const (
	// EnvToken is the only environment variable used to supply an external Agent token.
	EnvToken = "VANE_TOKEN"
	// EnvURL is the optional default WebSocket endpoint URL for CLI / MCP commands.
	EnvURL = "VANE_URL"
	// EnvHostPubKey is the optional default pinned Ed25519 host public key (base64url).
	EnvHostPubKey = "VANE_HOST_PUB_KEY"
	// EnvRelayToken is the optional bearer token for self-hosted relay servers.
	EnvRelayToken = "VANE_RELAY_TOKEN"
)

// RejectPlaintextTokenFlag scans CLI arguments and fails fast if a caller tries
// to pass a plaintext --token / --relay-token flag (RFC 0003 Section 2.2).
func RejectPlaintextTokenFlag(args []string) error {
	for _, a := range args {
		if a == "--" {
			break
		}
		if a == "--token" || a == "-token" ||
			strings.HasPrefix(a, "--token=") || strings.HasPrefix(a, "-token=") {
			return errors.New("安全策略禁止通过 --token 明文命令行参数传递凭证，请改用环境变量 VANE_TOKEN 或 --token-file（0600 权限）")
		}
		if a == "--relay-token" || a == "-relay-token" ||
			strings.HasPrefix(a, "--relay-token=") || strings.HasPrefix(a, "-relay-token=") {
			return errors.New("安全策略禁止通过 --relay-token 明文命令行参数传递中继凭证，请改用环境变量 VANE_RELAY_TOKEN 或 --relay-token-file（0600 权限）")
		}
	}
	return nil
}

func readSecretFile(flagName, path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("读取 %s 失败：%w", flagName, err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("%s 不能是目录：%s", flagName, path)
	}
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm&0o077 != 0 {
			return "", fmt.Errorf("%s 权限过宽（当前 %04o），要求 0600（仅当前用户可读）", flagName, perm)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("读取 %s 失败：%w", flagName, err)
	}
	tok := strings.TrimSpace(string(raw))
	if tok == "" {
		return "", fmt.Errorf("%s 文件内容为空", flagName)
	}
	return tok, nil
}

// LoadToken reads the external Agent token strictly from tokenFile (enforcing
// 0600 permissions on Unix) or the VANE_TOKEN environment variable.
func LoadToken(tokenFile string) (string, error) {
	if p := strings.TrimSpace(tokenFile); p != "" {
		return readSecretFile("--token-file", p)
	}
	if tok := strings.TrimSpace(os.Getenv(EnvToken)); tok != "" {
		return tok, nil
	}
	return "", fmt.Errorf("未提供 Agent 凭证：请设置环境变量 %s 或传入 --token-file（0600 权限）", EnvToken)
}

// LoadRelayToken reads the optional self-hosted Relay bearer token strictly from
// relayTokenFile (0600 permissions on Unix) or VANE_RELAY_TOKEN.
func LoadRelayToken(relayTokenFile string) (string, error) {
	if p := strings.TrimSpace(relayTokenFile); p != "" {
		return readSecretFile("--relay-token-file", p)
	}
	return strings.TrimSpace(os.Getenv(EnvRelayToken)), nil
}
