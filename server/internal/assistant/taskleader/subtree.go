package taskleader

// Link is a todo and its parent. The caller supplies the current saved relationship,
// including worker links created by a task plan.
type Link struct{ Todo, Parent string }

type Subtree map[string]bool

func Descendants(root string, links []Link) Subtree {
	if root == "" {
		return nil
	}
	children := make(map[string][]string)
	for _, link := range links {
		children[link.Parent] = append(children[link.Parent], link.Todo)
	}
	tree := Subtree{root: true}
	queue := []string{root}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		for _, child := range children[id] {
			if !tree[child] {
				tree[child] = true
				queue = append(queue, child)
			}
		}
	}
	return tree
}

// FollowupCreator identifies a follow-up bound to a Supervisor Agent and its root todo.
const FollowupCreator = "supervisor"
