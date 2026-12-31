package main

import (
	"runtime/debug"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSensorVersion(t *testing.T) {
	checkout := &debug.BuildInfo{
		GoVersion: "go1.27.0",
		Settings: []debug.BuildSetting{
			{Key: "vcs", Value: "git"},
			{Key: "vcs.revision", Value: "abc123"},
		},
	}
	assert.Equal(t, "v1.2.3", sensorVersion("v1.2.3", checkout))
	assert.Equal(t, "abc123 (go1.27.0)", sensorVersion("", checkout))
	assert.Equal(t, "devel (go1.27.0)", sensorVersion("", &debug.BuildInfo{GoVersion: "go1.27.0"}))
	assert.Equal(t, "devel", sensorVersion("", nil))
}
