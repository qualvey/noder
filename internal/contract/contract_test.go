package contract

import "maps"

import "testing"

func TestXHTTPRequiresVlessTLSAndSNI(t *testing.T) {
	valid := map[string]any{
		"tag": "xhttp", "server_address": "example.com", "server_port": 443,
		"security": "tls", "sni": "proxy.example.com", "transport_type": "xhttp",
	}
	if err := ValidateNodeContract(valid, "vless", true); err != nil {
		t.Fatalf("valid xhttp node rejected: %v", err)
	}

	for name, values := range map[string]map[string]any{
		"reality": func() map[string]any {
			copy := cloneValues(valid)
			copy["security"] = "reality"
			return copy
		}(),
		"missing sni": func() map[string]any {
			copy := cloneValues(valid)
			delete(copy, "sni")
			return copy
		}(),
	} {
		t.Run(name, func(t *testing.T) {
			if err := ValidateNodeContract(values, "vless", true); err == nil {
				t.Fatal("expected xhttp validation error")
			}
		})
	}
}

func cloneValues(values map[string]any) map[string]any {
	copy := make(map[string]any, len(values))
	maps.Copy(copy, values)
	return copy
}
