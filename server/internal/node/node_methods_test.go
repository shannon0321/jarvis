package node

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/node/androidmcp"
	"github.com/shannon0321/jarvis/server/internal/node/clipshare"
	nodeconditions "github.com/shannon0321/jarvis/server/internal/node/conditions"
	"github.com/shannon0321/jarvis/server/internal/node/machdiag"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// nodeRPC's adapter decodes a call's params into the method's own type once: a field the type does not have (a newer
// manager's) is ignored, empty params leave it zero, and params that do not decode are refused in the handlers' words,
// "bad <method> params", with the decoder's error as the cause.
func TestNodeRPCDecodesParamsIntoTheMethodsType(t *testing.T) {
	t.Parallel()
	type params struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	}
	var got []params
	h := rpcHandler("planted.decode", func(_ *Node, _ context.Context, p params) (string, error) {
		got = append(got, p)
		return "ok:" + p.Name, nil
	})
	for _, raw := range []string{`{"name":"a","count":2,"added_by_a_newer_manager":{"x":[1]}}`, ``, `null`} {
		out, err := h(nil, t.Context(), json.RawMessage(raw))
		if err != nil || out == nil {
			t.Fatalf("%q: %v, %v", raw, out, err)
		}
	}
	if want := []params{{"a", 2}, {}, {}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("decoded %+v, want %+v", got, want)
	}
	out, err := h(nil, t.Context(), json.RawMessage(`{"count":"two"}`))
	var cause *json.UnmarshalTypeError
	if out != nil || err == nil || err.Error() != "bad planted.decode params" || !errors.As(err, &cause) {
		t.Fatalf("undecodable params: %v, %v (want bad planted.decode params, caused by the decoder's error)", out, err)
	}
	if len(got) != 3 {
		t.Fatalf("the handler ran on params that did not decode: %+v", got)
	}
}

// A method that takes json.RawMessage is handed the params themselves, the same bytes: model.run clears
// them after reading, and a copy would leave the original uncleared.
func TestNodeRPCHandsRawParamsOverAsTheyCame(t *testing.T) {
	t.Parallel()
	raw := json.RawMessage(` {"password":"aHVudGVyMg=="} `)
	h := rpcHandler("planted.raw", func(_ *Node, _ context.Context, p json.RawMessage) (any, error) {
		if &p[0] != &raw[0] || len(p) != len(raw) {
			t.Errorf("handed %q, a copy of the params", p)
		}
		clear(p)
		return nil, nil
	})
	if _, err := h(nil, t.Context(), raw); err != nil {
		t.Fatal(err)
	}
	if strings.Trim(string(raw), "\x00") != "" {
		t.Fatalf("the params were not cleared in place: %q", raw)
	}
}

// Every registration is checked where it is made: a name the table cannot answer, a missing handler and a second
// registration are refused, each for its own reason.
func TestMethodTableAdmitsOnlyNamesItCanAnswer(t *testing.T) {
	t.Parallel()
	handler := func(*Node, context.Context, json.RawMessage) (any, error) { return nil, nil }
	var table methodTable
	table.register("planted.kept", handler)
	for _, tc := range []struct {
		name methodName
		h    methodHandler
		want error // nil: admitted
	}{
		{"machine.planted", handler, nil},
		{"sessions.planted", handler, nil}, // sessions., not session.
		{"", handler, errUnnamedMethod},
		{"machine.planted", nil, errNoHandler},
		{"planted.kept", handler, errRegisteredTwice},
		{"assistant.segment.planted", handler, errReservedPrefix},
		{"node.update.planted", handler, errReservedPrefix},
		{"plugin.node.planted", handler, errReservedPrefix},
		{nodeproto.SourceSend, handler, errDeliveryAlias},
		{nodeproto.OwnerInterrupt, handler, errDeliveryAlias},
		{nodeproto.OwnerCardAnswer, handler, errDeliveryAlias},
		{"session.planted", handler, errSessionBound},
		{"terminal.planted", handler, errSessionBound},
		{"assistant.send", handler, errSessionBound},
		{assistantwire.DeviceAssistantAnswerAgain, handler, errSessionBound},
		{"assistant.permissions.reset", handler, errSessionBound},
		{"codex.answer", handler, errSessionBound},
	} {
		err := table.admit(tc.name, tc.h)
		if tc.want == nil && err != nil || tc.want != nil && !errors.Is(err, tc.want) {
			t.Errorf("admit(%q): %v, want %v", tc.name, err, tc.want)
		}
	}
	if _, _, ok := table.answer(nil, t.Context(), "machine.planted", nil); ok {
		t.Fatal("admit changed the table")
	}
}

// A domain that registers a session-bound method panics when the node starts, at the init() that does it, and the
// table never holds it: the shared decode and the session middleware a table entry would skip stay in front of it.
func TestNodeRPCPanicsOnARefusedName(t *testing.T) {
	const planted methodName = "session.planted"
	func() {
		defer func() {
			msg, _ := recover().(string)
			if !strings.Contains(msg, `"session.planted"`) || !strings.Contains(msg, errSessionBound.Error()) ||
				!strings.Contains(msg, `AGENTS/03-server-entry-points.md`) {
				t.Fatalf("nodeRPC(%q) panicked with %q, want the refusal and the doc", planted, msg)
			}
		}()
		nodeRPC(planted, func(*Node, context.Context, json.RawMessage) (any, error) { return nil, nil })
	}()
	if _, _, ok := nodeMethods.answer(nil, t.Context(), planted, nil); ok {
		t.Fatalf("the table holds %s", planted)
	}
}

// The methods that moved from handleMethod's switch into the table answer through Node.handle as the switch had them
// answer: the same result and the same error, for params they take and params they refuse. before is the switch's
// case as it was; for machine.ports and machine.processes, which decoded their params themselves, it includes that
// decode. Calls with effects (a kill, a service action, a secret, a model request) use params refused before anything
// runs. clipboard.get is only looked up: answering it reads this computer's clipboard.
func TestMethodsMovedToTheTableAnswerAsBefore(t *testing.T) {
	moved := []methodName{"sessions.history", "node.doctor", "node.doctor.fix",
		proto.MethodMachineNetwork, proto.MethodRoutineCheck,
		proto.MethodModelHTTP, proto.MethodModelRun, methodClipboardGet, methodClipboardSet, proto.MethodMachinePorts,
		proto.MethodMachineProcesses, proto.MethodMachineProcessKill, proto.MethodMachineServices,
		proto.MethodMachineServiceLogs, proto.MethodMachineServiceAction}
	for _, m := range moved {
		if nodeMethods.handlers[m] == nil {
			t.Errorf("%s is not in the method table", m)
		}
	}

	type handler = func(*Node, context.Context, json.RawMessage) (any, error)
	decoded := func(method string, call func(n *Node, ctx context.Context, raw json.RawMessage) (any, error, bool)) handler {
		return func(n *Node, ctx context.Context, raw json.RawMessage) (any, error) {
			if out, err, ok := call(n, ctx, raw); ok {
				return out, err
			}
			return nil, errors.New("bad " + method + " params")
		}
	}
	ports := decoded(proto.MethodMachinePorts, func(n *Node, ctx context.Context, raw json.RawMessage) (any, error, bool) {
		var p proto.MachinePortsParams
		if len(raw) > 0 && json.Unmarshal(raw, &p) != nil {
			return nil, nil, false
		}
		out, err := n.machineService().Ports(ctx, p)
		return out, err, true
	})
	processes := decoded(proto.MethodMachineProcesses, func(n *Node, ctx context.Context, raw json.RawMessage) (any, error, bool) {
		var p proto.MachineProcessesParams
		if len(raw) > 0 && json.Unmarshal(raw, &p) != nil {
			return nil, nil, false
		}
		out, err := n.machineService().Processes(ctx, p)
		return out, err, true
	})
	plain := func() *Node { return &Node{} }

	for _, tc := range []struct {
		method methodName
		params string
		node   func() *Node
		before handler
		want   string // the error both answer ("": none)
	}{
		{"sessions.history", `{"since":"2026-01-01T00:00:00Z","source":"runtime","limit":1}`, plain,
			func(n *Node, ctx context.Context, p json.RawMessage) (any, error) { return n.sessionsHistory(ctx, p) }, ""},
		{"sessions.history", `{"since":`, plain,
			func(n *Node, ctx context.Context, p json.RawMessage) (any, error) { return n.sessionsHistory(ctx, p) },
			"sessions.history: malformed params"},
		{"node.doctor", `{"fix":"yes"}`, plain,
			func(n *Node, ctx context.Context, p json.RawMessage) (any, error) { return n.doctor(ctx, p, false) },
			"bad node.doctor params"},
		{"node.doctor.fix", `{"fix":"yes"}`, plain,
			func(n *Node, ctx context.Context, p json.RawMessage) (any, error) { return n.doctor(ctx, p, true) },
			"bad node.doctor params"},
		{proto.MethodMachineNetwork, `{"unknown_field":true}`, plain, func(n *Node, ctx context.Context, p json.RawMessage) (any, error) {
			return n.machineService().Network(ctx, p)
		}, ""},
		{proto.MethodRoutineCheck, `{"command":"","timeout":1}`, plain,
			func(_ *Node, ctx context.Context, p json.RawMessage) (any, error) { return routineCheck(ctx, p) },
			"invalid routine check command or timeout"},
		{proto.MethodModelHTTP, `{"url":1}`, plain,
			func(_ *Node, ctx context.Context, p json.RawMessage) (any, error) { return modelHTTP(ctx, p) }, ""},
		{proto.MethodModelRun, `{"launcher":`, plain, (*Node).modelRun, "model.run: bad params"},
		{methodClipboardSet, `{"mime":`, plain,
			func(_ *Node, ctx context.Context, p json.RawMessage) (any, error) { return clipshare.Set(ctx, p) }, ""},
		{proto.MethodMachinePorts, `[1]`, plain, ports, "bad machine.ports params"},
		{proto.MethodMachinePorts, `{"protocol":"icmp"}`, plain, ports, `invalid protocol "icmp": expected tcp or udp`},
		{proto.MethodMachineProcesses, `{"sort":7}`, plain, processes, "bad machine.processes params"},
		{proto.MethodMachineProcesses, `{"sort":"size"}`, plain, processes,
			`invalid sort "size": expected cpu, memory, or uptime`},
		{proto.MethodMachineProcessKill, ``, plain, func(n *Node, ctx context.Context, p json.RawMessage) (any, error) {
			return n.machineService().ProcessKill(ctx, p)
		}, "bad machine.process.kill params"},
		{proto.MethodMachineProcessKill, `{"pid":1,"signal":"SIGTERM"}`, plain, func(n *Node, ctx context.Context, p json.RawMessage) (any, error) {
			return n.machineService().ProcessKill(ctx, p)
		},
			"refusing to signal system or invalid PID"},
		{proto.MethodMachineServiceLogs, `{`, plain, func(n *Node, ctx context.Context, p json.RawMessage) (any, error) {
			return n.machineService().ServiceLogsRPC(ctx, p)
		}, "invalid machine.service_logs params"},
		{proto.MethodMachineServiceAction, `{"kind":"systemd"}`, plain, func(n *Node, ctx context.Context, p json.RawMessage) (any, error) {
			return n.machineService().ServiceAction(ctx, p)
		}, ""},
		{proto.MethodMachineDiagnose, `{"sections":1}`, plain,
			func(_ *Node, ctx context.Context, p json.RawMessage) (any, error) { return machdiag.Diagnose(ctx, p) }, ""},
		{proto.MethodMachineCleanup, `{"ids":1}`, plain,
			func(_ *Node, ctx context.Context, p json.RawMessage) (any, error) { return machdiag.Cleanup(ctx, p) }, ""},
		{proto.MethodMachineStorageHotspots, `{"paths":`, plain, func(n *Node, ctx context.Context, p json.RawMessage) (any, error) {
			return n.machineService().StorageHotspotsRPC(ctx, p)
		}, ""},
		{proto.MethodMachineStorageCleanup, `{"ids":`, plain, func(n *Node, ctx context.Context, p json.RawMessage) (any, error) {
			return n.machineService().StorageCleanup(ctx, p)
		}, ""},
		{proto.MethodMachineToolchain, `{"refresh":1}`, plain, func(n *Node, ctx context.Context, p json.RawMessage) (any, error) {
			return n.machineService().ToolchainRPC(ctx, p)
		}, "bad machine.toolchain params"},
	} {
		t.Run(string(tc.method)+" "+tc.params, func(t *testing.T) {
			// Each call has its own params: model.run clears the ones they are handed.
			got, gotErr := tc.node().handle(t.Context(), string(tc.method), json.RawMessage(tc.params))
			want, wantErr := tc.before(tc.node(), t.Context(), json.RawMessage(tc.params))
			if !reflect.DeepEqual(got, want) {
				t.Errorf("answered %#v, before %#v", got, want)
			}
			if wireError(gotErr) != wireError(wantErr) {
				t.Errorf("answered error %q, before %q", wireError(gotErr), wireError(wantErr))
			}
			if tc.want != "" && (gotErr == nil || gotErr.Error() != tc.want) {
				t.Errorf("error %v, want %q", gotErr, tc.want)
			}
		})
	}
}

// wireError is how an error reaches the manager: an *rpc.Error as it is, any other by its text (rpc's reply).
func wireError(err error) string {
	var coded *rpc.Error
	switch {
	case err == nil:
		return ""
	case errors.As(err, &coded):
		b, _ := json.Marshal(coded)
		return string(b)
	}
	return err.Error()
}

func TestAndroidStatusRegistrationKeepsDisabledNodeIdle(t *testing.T) {
	n := &Node{androidMCP: androidmcp.New(androidmcp.Dependencies{Home: t.TempDir()})}
	data, err, answered := nodeMethods.answer(n, t.Context(), methodName(nodeproto.AndroidStatus), json.RawMessage(`{}`))
	if answered != androidmcp.Supported() || slices.Contains(n.capabilities(), nodeproto.AndroidMCP) != answered {
		t.Fatalf("registration and capability: answered=%t, capabilities=%v", answered, n.capabilities())
	}
	if answered && (err != nil || data != (proto.AndroidStatus{})) {
		t.Fatalf("disabled status = %+v, err = %v", data, err)
	}
}

func TestDeliveryLinkCapabilityMatchesConfiguredProbe(t *testing.T) {
	t.Parallel()
	if !slices.Contains(nodeproto.Announced, nodeproto.ConditionProbeCaps) || slices.Contains(nodeproto.Required, nodeproto.ConditionProbeCaps) {
		t.Fatalf("%s must be statically announced and non-required", nodeproto.ConditionProbeCaps)
	}
	if slices.Contains(nodeproto.Announced, nodeproto.ConditionDeliveryLink) || slices.Contains(nodeproto.Required, nodeproto.ConditionDeliveryLink) {
		t.Fatal("optional delivery_link probe became a default or required capability")
	}
	absPath := filepath.Join(t.TempDir(), "delivery-link")
	validEnv, err := json.Marshal(map[string][]string{nodeproto.DeliveryLinkCommand: {absPath}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		node *Node
		want bool
	}{
		{"nil conditions", &Node{}, false},
		{"unset env", &Node{conditions: nodeconditions.New(nodeconditions.Dependencies{Environment: func(string) string { return "" }})}, false},
		{"other command only", &Node{conditions: nodeconditions.New(nodeconditions.Dependencies{Environment: func(string) string { return `{"other":["` + filepath.ToSlash(absPath) + `"]}` }})}, false},
		{"relative path", &Node{conditions: nodeconditions.New(nodeconditions.Dependencies{Environment: func(string) string { return `{"delivery_link":["relative-bin"]}` }})}, false},
		{"valid absolute path", &Node{conditions: nodeconditions.New(nodeconditions.Dependencies{Environment: func(string) string { return string(validEnv) }})}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			caps := tc.node.capabilities()
			if !slices.Contains(caps, nodeproto.ConditionProbeCaps) {
				t.Fatalf("missing static capability %s in %v", nodeproto.ConditionProbeCaps, caps)
			}
			if got := slices.Contains(caps, nodeproto.ConditionDeliveryLink); got != tc.want {
				t.Fatalf("announced %s = %t, want %t", nodeproto.ConditionDeliveryLink, got, tc.want)
			}
		})
	}
}
