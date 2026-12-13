package main

import (
	"strings"
	"testing"
)

func TestLoadServeICEConfigDefaultsToLoopbackForLocalDevelopment(t *testing.T) {
	t.Setenv("HAMI_SFU_REQUIRE_PUBLIC_ICE", "")
	t.Setenv("HAMI_SFU_ICE_PUBLIC_IP", "")
	t.Setenv("HAMI_SFU_ICE_PORT_MIN", "")
	t.Setenv("HAMI_SFU_ICE_PORT_MAX", "")

	config, err := loadServeICEConfig()
	if err != nil {
		t.Fatalf("loadServeICEConfig: %v", err)
	}
	if config.advertisedIP != nil || config.portMin != 0 || config.portMax != 0 {
		t.Fatalf("expected loopback-only local config, got %+v", config)
	}
}

func TestLoadServeICEConfigFailsClosedWhenPublicICEIsRequired(t *testing.T) {
	t.Setenv("HAMI_SFU_REQUIRE_PUBLIC_ICE", "true")
	t.Setenv("HAMI_SFU_ICE_PUBLIC_IP", "")
	t.Setenv("HAMI_SFU_ICE_PORT_MIN", "")
	t.Setenv("HAMI_SFU_ICE_PORT_MAX", "")

	_, err := loadServeICEConfig()
	if err == nil || !strings.Contains(err.Error(), "loopback-only ICE cannot serve remote clients") {
		t.Fatalf("expected explicit public ICE configuration error, got %v", err)
	}
}

func TestLoadServeICEConfigAcceptsPublicUDPRangeWhenRequired(t *testing.T) {
	t.Setenv("HAMI_SFU_REQUIRE_PUBLIC_ICE", "true")
	t.Setenv("HAMI_SFU_ICE_PUBLIC_IP", "1.1.1.1")
	t.Setenv("HAMI_SFU_ICE_PORT_MIN", "40000")
	t.Setenv("HAMI_SFU_ICE_PORT_MAX", "41000")

	config, err := loadServeICEConfig()
	if err != nil {
		t.Fatalf("loadServeICEConfig: %v", err)
	}
	if config.advertisedIP == nil || config.advertisedIP.String() != "1.1.1.1" || config.portMin != 40000 || config.portMax != 41000 {
		t.Fatalf("unexpected public ICE config: %+v", config)
	}
}

func TestLoadServeICEConfigRejectsInvalidPublicICERequirement(t *testing.T) {
	t.Setenv("HAMI_SFU_REQUIRE_PUBLIC_ICE", "sometimes")
	t.Setenv("HAMI_SFU_ICE_PUBLIC_IP", "")
	t.Setenv("HAMI_SFU_ICE_PORT_MIN", "")
	t.Setenv("HAMI_SFU_ICE_PORT_MAX", "")

	_, err := loadServeICEConfig()
	if err == nil || !strings.Contains(err.Error(), "HAMI_SFU_REQUIRE_PUBLIC_ICE must be a boolean") {
		t.Fatalf("expected invalid boolean error, got %v", err)
	}
}

func TestPublicServeListenerRequiresPublicICEConfiguration(t *testing.T) {
	t.Setenv("HAMI_SFU_REQUIRE_PUBLIC_ICE", "")
	t.Setenv("HAMI_SFU_ICE_PUBLIC_IP", "")
	t.Setenv("HAMI_SFU_ICE_PORT_MIN", "")
	t.Setenv("HAMI_SFU_ICE_PORT_MAX", "")

	for _, address := range []string{"0.0.0.0:8080", ":8080", "[::]:8080", "192.0.2.10:8080"} {
		t.Run(address, func(t *testing.T) {
			_, err := loadServeICEConfigForListenAddress(address)
			if err == nil || !strings.Contains(err.Error(), "loopback-only ICE cannot serve remote clients") {
				t.Fatalf("public listener %q must fail closed without public ICE settings; got %v", address, err)
			}
		})
	}
}

func TestLoopbackServeListenerKeepsLocalDevelopmentDefaults(t *testing.T) {
	t.Setenv("HAMI_SFU_REQUIRE_PUBLIC_ICE", "")
	t.Setenv("HAMI_SFU_ICE_PUBLIC_IP", "")
	t.Setenv("HAMI_SFU_ICE_PORT_MIN", "")
	t.Setenv("HAMI_SFU_ICE_PORT_MAX", "")

	for _, address := range []string{"127.0.0.1:8080", "[::1]:8080"} {
		t.Run(address, func(t *testing.T) {
			config, err := loadServeICEConfigForListenAddress(address)
			if err != nil {
				t.Fatalf("loopback listener should allow local ICE defaults: %v", err)
			}
			if config.advertisedIP != nil || config.portMin != 0 || config.portMax != 0 {
				t.Fatalf("expected local default ICE config, got %+v", config)
			}
		})
	}
}

func TestPublicServeListenerAcceptsCompletePublicICEConfiguration(t *testing.T) {
	t.Setenv("HAMI_SFU_REQUIRE_PUBLIC_ICE", "")
	t.Setenv("HAMI_SFU_ICE_PUBLIC_IP", "1.1.1.1")
	t.Setenv("HAMI_SFU_ICE_PORT_MIN", "40000")
	t.Setenv("HAMI_SFU_ICE_PORT_MAX", "41000")

	config, err := loadServeICEConfigForListenAddress("0.0.0.0:8080")
	if err != nil {
		t.Fatalf("public listener with public ICE config: %v", err)
	}
	if config.advertisedIP == nil || config.advertisedIP.String() != "1.1.1.1" || config.portMin != 40000 || config.portMax != 41000 {
		t.Fatalf("unexpected public ICE config: %+v", config)
	}
}

func TestPublicServeListenerCannotDisablePublicICERequirement(t *testing.T) {
	t.Setenv("HAMI_SFU_REQUIRE_PUBLIC_ICE", "false")
	t.Setenv("HAMI_SFU_ICE_PUBLIC_IP", "")
	t.Setenv("HAMI_SFU_ICE_PORT_MIN", "")
	t.Setenv("HAMI_SFU_ICE_PORT_MAX", "")

	_, err := loadServeICEConfigForListenAddress("0.0.0.0:8080")
	if err == nil || !strings.Contains(err.Error(), "loopback-only ICE cannot serve remote clients") {
		t.Fatalf("explicit false must not disable the public-listener safety requirement; got %v", err)
	}
}
