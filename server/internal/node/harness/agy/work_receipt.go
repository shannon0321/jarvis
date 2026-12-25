package agy

import (
	"encoding/json"
	"os"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

// RecordWorkReceipt keeps the ACP call and result available to native history
// readers. The active controller is the only writer for its conversation.
func (ref Ref) RecordWorkReceipt(result proto.Item) error {
	brain, err := ref.open()
	if err != nil {
		return err
	}
	defer brain.Close()
	info, err := regularStat(brain, overlayPath)
	if err != nil {
		return err
	}
	fields := map[string]json.RawMessage{"version": json.RawMessage(`1`)}
	var ov overlay
	if info != nil {
		ov, err = loadOverlay(brain, info, &fields)
		if err != nil {
			return err
		}
	}
	for _, prior := range ov.WorkReceipts {
		if prior.CallID == result.ToolUseID {
			return nil
		}
	}
	record := nativeWorkReceipt{CallID: result.ToolUseID, At: result.TS, Name: result.ToolName,
		Input: transcript.ClipToolInput(result.ToolInput), Value: result.WorkReceipt}
	encoded, err := json.Marshal(append(ov.WorkReceipts, record))
	if err != nil {
		return err
	}
	fields["work_receipts"] = encoded
	data, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if len(data) >= maxOverlayBytes {
		return os.ErrInvalid
	}
	return writeMetadata(brain, overlayPath, json.RawMessage(data))
}

func receiptItems(receipts []nativeWorkReceipt) []proto.Item {
	items := make([]proto.Item, 0, len(receipts)*2)
	for _, record := range receipts {
		if record.CallID == "" || record.Value == nil {
			continue
		}
		id := "agy-acp-" + agyDigest(record.CallID)
		call := proto.Item{ID: id + "#0", TS: record.At, Role: "assistant", Kind: proto.KindToolUse,
			ToolUseID: record.CallID, ToolName: record.Name, ToolInput: record.Input}
		result := proto.Item{ID: id + "#1", TS: record.At, Role: "user", Kind: proto.KindToolResult,
			ToolUseID: record.CallID, Outcome: &proto.ToolOutcome{Status: proto.OutcomeOK}, WorkReceipt: record.Value}
		turnmodel.ProjectWorkOperation(&result, record.Value.Tool)
		if collaboration := turnmodel.CollaborationCall(&call); collaboration != nil {
			call.Facets = &proto.ItemFacets{Collaboration: collaboration}
			result.Facets = &proto.ItemFacets{Collaboration: turnmodel.WorkCollaborationResult(*collaboration, &result)}
		}
		items = append(items, call, result)
	}
	return items
}
