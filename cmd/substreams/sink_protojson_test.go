package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSinkProtoJSON_ModuleIsOptional(t *testing.T) {
	assert.NoError(t, sinkProtoJSONCmd.ValidateArgs([]string{"my.spkg"}))
	assert.NoError(t, sinkProtoJSONCmd.ValidateArgs([]string{"my.spkg", "map_events"}))
	assert.Error(t, sinkProtoJSONCmd.ValidateArgs([]string{"my.spkg", "map_events", "100:200"}))
}
