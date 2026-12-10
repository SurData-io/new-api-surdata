package common

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWalleToolSchemaCanonicalizesOptedInTools(t *testing.T) {
	input := []byte(`{"model":"kimi","stream":true,"tool_choice":{"type":"function","function":{"name":"lookup"}},"messages":[{"role":"user","content":"find it"}],"tools":[
		{"type":"function","function":{"name":"lookup","strict":true,"parameters":{"type":"object","properties":{"a":{"type":"string","minLength":10,"maxLength":2}}}}},
		{"type":"function","function":{"name":"unchanged","parameters":{"type":"object","properties":{"z":{"type":"string"},"a":{"type":"number"}}}}},
		{"type":"function","function":{"name":"argumentless"}},
		{"type":"custom","custom":{"name":"freeform"}}
	]}`)
	policy := map[string]any{
		"operations": []map[string]any{{"mode": "walle_tool_schema"}},
	}
	original, err := ApplyParamOverride(input, nil, nil)
	require.NoError(t, err)
	require.Equal(t, input, original)

	output, err := ApplyParamOverride(input, policy, nil)
	require.NoError(t, err)
	require.JSONEq(t, `{"model":"kimi","stream":true,"tool_choice":{"type":"function","function":{"name":"lookup"}},"messages":[{"role":"user","content":"find it"}],"tools":[
		{"type":"function","function":{"name":"lookup","strict":true,"parameters":{"type":"object","properties":{"a":{}}}}},
		{"type":"function","function":{"name":"unchanged","parameters":{"type":"object","properties":{"z":{"type":"string"},"a":{"type":"number"}}}}},
		{"type":"function","function":{"name":"argumentless"}},
		{"type":"custom","custom":{"name":"freeform"}}
	]}`, string(output))
	require.Contains(t, string(output), `"properties":{"z":{"type":"string"},"a":{"type":"number"}}`)
}

func TestWalleToolSchemaRejectsSchemaWithoutFiniteInstance(t *testing.T) {
	input := []byte(`{"tools":[{"type":"function","function":{"name":"lookup","parameters":{
		"type":"object","properties":{"node":{"$ref":"#/$defs/Node"}},
		"$defs":{"Node":{"type":"object","properties":{"next":{"$ref":"#/$defs/Node"}},"required":["next"]}}
	}}}]}`)
	policy := map[string]any{
		"operations": []map[string]any{{"mode": "walle_tool_schema"}},
	}
	output, err := ApplyParamOverride(input, policy, nil)
	require.Nil(t, output)
	rejected, ok := AsParamOverrideReturnError(err)
	require.True(t, ok)
	require.Equal(t, http.StatusBadRequest, rejected.StatusCode)
	require.Equal(t, "walle_invalid_tool_schema", rejected.Code)
	require.True(t, rejected.SkipRetry)
}
