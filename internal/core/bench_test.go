package core

import (
	"fmt"
	"testing"
)

var benchCapabilities []Capability

func BenchmarkSearchCapabilities(b *testing.B) {
	caps := make([]Capability, 0, 1000)
	for i := 0; i < 1000; i++ {
		caps = append(caps, NewCapability(
			fmt.Sprintf("cap-%d", i),
			fmt.Sprintf("Capability %d", i),
			"deploy and manage containerized services",
			WorkstationAgent,
			CapabilityTypeTool,
		))
	}
	req := CapabilitySearchRequest{Query: "deploy service", Limit: 20}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchCapabilities = SearchCapabilities(caps, req)
	}
}
