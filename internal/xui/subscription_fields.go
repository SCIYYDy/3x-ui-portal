package xui

import "strings"

// These stream options require client fields that the two subscription formats
// do not both emit. Options used only by the listener do not affect export.
func (s rawStreamSettings) subscriptionIssue(network string, xhttp map[string]any) string {
	for _, mask := range s.FinalMask {
		if configured(mask) {
			return "订阅无法导出自定义 finalmask"
		}
	}
	if r := s.RealitySettings; s.Security == "reality" && r != nil &&
		(r.MLDSASeed != "" || (r.Settings != nil && r.Settings.MLDSAVerify != "")) {
		return "订阅无法导出 REALITY mldsa65Verify"
	}
	switch network {
	case "tcp":
		header := ""
		if s.TCPSettings != nil {
			header = s.TCPSettings.Header.Type
		}
		if s.RAWSettings != nil {
			header = s.RAWSettings.Header.Type
		}
		if header != "" && header != "none" {
			return "订阅无法导出 RAW 自定义 header"
		}
	case "ws":
		if s.WSSettings != nil {
			for key, value := range s.WSSettings.Headers {
				if value != "" && !strings.EqualFold(key, "host") {
					return "订阅仅导出 WebSocket Host，无法导出其他请求头"
				}
			}
		}
	case "grpc":
		if s.GRPCSettings != nil && s.GRPCSettings.MultiMode {
			return "订阅无法导出 gRPC multiMode"
		}
	case "xhttp":
		for key, value := range xhttp {
			if !configured(value) {
				continue
			}
			switch key {
			case "path", "host":
				if _, ok := value.(string); ok {
					continue
				}
			case "mode":
				if value == "auto" || value == "packet-up" || value == "stream-up" || value == "stream-one" {
					continue
				}
			case "xPaddingBytes":
				if value == "100-1000" {
					continue
				}
			case "scMinPostsIntervalMs":
				if value == "30" || value == float64(30) {
					continue
				}
			case "scMaxBufferedPosts", "scStreamUpServerSecs", "serverMaxHeaderBytes", "h2Params":
				continue // listener-side tuning
			}
			return "订阅无法完整导出 XHTTP 扩展参数"
		}
	}
	return ""
}

func configured(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case string:
		return v != ""
	case bool:
		return v
	case float64:
		return v != 0
	case map[string]any:
		return len(v) > 0
	case []any:
		return len(v) > 0
	default:
		return true
	}
}
