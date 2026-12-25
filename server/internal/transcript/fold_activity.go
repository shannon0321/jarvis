package transcript

import (
	"encoding/json"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

const (
	foldActivityPathsMax   = 16
	foldActivityPathsBytes = 1024
	foldActivityKindChars  = 64
	foldActivityToolChars  = 64
	foldActivityLabelChars = 120
)

func foldActivity(run []proto.Item, results map[string]*proto.Item) *proto.FoldActivity {
	var activity proto.FoldActivity
	var reads, edits workPaths
	latest := -1
	for i, item := range run {
		switch item.Kind {
		case proto.KindThinking:
			if strings.TrimSpace(item.Text) != "" {
				latest = i
			}
		case proto.KindToolUse:
			latest = i
			if files := activityFileSet(item, &reads, &edits); files != nil {
				result := results[item.ToolUseID] // a commentary item can divide the call and result into separate runs
				if result != nil && turnmodel.ToolStatusOfResult(result) == proto.ToolStatusCompleted {
					for _, file := range activityToolPaths(item) {
						files.add(file)
					}
				}
			}
		}
	}
	if latest >= 0 {
		activity.Latest = latestFoldStep(run[latest])
	}
	activity.ReadFiles, activity.EditedFiles = len(reads.seen), len(edits.seen)
	activity.ReadPaths, activity.EditedPaths = reads.list, edits.list
	activity.ReadPathsTruncated = len(reads.list) < activity.ReadFiles
	activity.EditedPathsTruncated = len(edits.list) < activity.EditedFiles
	return &activity
}

func activityFileSet(item proto.Item, reads, edits *workPaths) *workPaths {
	if turnmodel.ToolKind(item) == proto.ToolKindRead {
		return reads
	}
	if turnmodel.IsEditLike(item) {
		return edits
	}
	return nil
}

func latestFoldStep(item proto.Item) *proto.FoldStep {
	if item.Kind == proto.KindThinking {
		return &proto.FoldStep{Kind: proto.KindThinking}
	}
	kind := turnmodel.ToolKind(item)
	var label string
	if item.Facets != nil && item.Facets.Tool != nil {
		label = oneLine(item.Facets.Tool.Title, foldActivityLabelChars)
	}
	if label == "" && (kind == proto.ToolKindRead || turnmodel.IsEditLike(item)) {
		if files := activityToolPaths(item); len(files) > 0 {
			label = files[0]
		}
	}
	if label == "" {
		label = turnmodel.ToolInputField(item, "description")
	}
	return &proto.FoldStep{
		Kind: oneLine(kind, foldActivityKindChars),
		Tool: oneLine(item.ToolName, foldActivityToolChars), Label: oneLine(label, foldActivityLabelChars),
	}
}

func activityToolPaths(item proto.Item) []string {
	var files []string
	if item.Facets != nil && item.Facets.Tool != nil {
		for _, loc := range item.Facets.Tool.Locations {
			if file := cleanWorkPath(loc.Path); file != "" {
				files = append(files, file)
			}
		}
	}
	if len(files) != 0 {
		return files
	}
	// Older items (and some native tools) only identify the file in the legacy input.
	var in struct {
		FilePath     string `json:"file_path"`
		NotebookPath string `json:"notebook_path"`
		Path         string `json:"path"`
	}
	if json.Unmarshal(item.ToolInput, &in) == nil {
		for _, s := range []string{in.FilePath, in.NotebookPath, in.Path} {
			if file := cleanWorkPath(s); file != "" {
				return []string{file}
			}
		}
	}
	return nil
}

type workPaths struct {
	seen  map[string]struct{}
	list  []string
	bytes int // encoded strings plus one separator per entry
}

func (p *workPaths) add(file string) {
	if _, seen := p.seen[file]; seen {
		return
	}
	if p.seen == nil {
		p.seen = make(map[string]struct{})
	}
	p.seen[file] = struct{}{}
	if len(p.list) == foldActivityPathsMax || len(file) > foldActivityPathsBytes {
		return
	}
	encoded, _ := json.Marshal(file)
	size := p.bytes + len(encoded) + 1
	if size+1 <= foldActivityPathsBytes { // account for array brackets
		p.list = append(p.list, file)
		p.bytes = size
	}
}
