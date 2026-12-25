package supervision

import "testing"

func TestSupervisorPlacementFollowsCanonicalWorkerDirectories(t *testing.T) {
	t.Parallel()
	nodes := []PlacementNode{
		{ID: "hub", Home: "/home/owner", Workbench: "/work/desk", Eligible: true},
		{ID: "desk", Home: "/Users/owner", Eligible: true},
		{ID: "offline", Home: "/home/owner"},
		{ID: "restricted", Home: "/home/owner"},
	}
	worker := func(machine, dir string) WorkerPlace {
		return WorkerPlace{Machine: machine, Directory: dir}
	}
	cases := []struct {
		name    string
		workers []WorkerPlace
		machine string
		dir     string
	}{
		{"single worker", []WorkerPlace{worker("desk", "/work/desk/app")}, "desk", "/work/desk/app"},
		{"same directory", []WorkerPlace{worker("desk", "/work/desk/app/"), worker("desk", "/work/desk/app")}, "desk", "/work/desk/app"},
		{"same machine across projects", []WorkerPlace{worker("desk", "/work/desk/projects/a"), worker("desk", "/work/desk/projects/b")}, "desk", "/work/desk/projects"},
		{"home is not a workbench by itself", []WorkerPlace{{Machine: "desk", Directory: "/Users/owner/a", Primary: true}, worker("desk", "/Users/owner/b")}, "desk", "/Users/owner/a"},
		{"a worker explicitly selected home", []WorkerPlace{worker("desk", "/Users/owner"), worker("desk", "/Users/owner/b")}, "desk", "/Users/owner"},
		{"no common root uses the principal work", []WorkerPlace{worker("desk", "/opt/service-a"), {Machine: "desk", Directory: "/srv/service-b", Primary: true}}, "desk", "/srv/service-b"},
		{"no principal work uses the busiest directory", []WorkerPlace{worker("desk", "/opt/service-a"), worker("desk", "/srv/service-b"), worker("desk", "/srv/service-b")}, "desk", "/srv/service-b"},
		{"cross-device keeps the controller's worker", []WorkerPlace{worker("desk", "/Users/owner/project"), worker("hub", "/work/desk/other")}, "hub", "/work/desk/other"},
		{"cross-device controller workbench", []WorkerPlace{worker("desk", "/Users/owner/project"), worker("offline", "/srv/project")}, "hub", "/work/desk"},
		{"unavailable worker host", []WorkerPlace{worker("offline", "/work/other")}, "hub", "/work/desk"},
		{"restricted worker host", []WorkerPlace{worker("restricted", "/work/other")}, "hub", "/work/desk"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := ResolveSupervisorPlacement(PlacementInput{Controller: "hub", Nodes: nodes, Workers: tc.workers})
			if got.Machine != tc.machine || got.Directory != tc.dir {
				t.Fatalf("placement = %+v, want %s %s", got, tc.machine, tc.dir)
			}
		})
	}
}

func TestSupervisorPlacementPreservesOverridesAndPrefersMappedRepositories(t *testing.T) {
	t.Parallel()
	in := PlacementInput{
		Controller: "hub",
		Nodes: []PlacementNode{
			{ID: "hub", Home: "/home/owner", Workbench: "/work/desk", Repositories: []string{"/srv/repository"}, Eligible: true},
			{ID: "desk", Home: "/Users/owner", Eligible: true},
		},
		Workers: []WorkerPlace{{Machine: "desk", Directory: "/work/desk/project"}, {Machine: "offline", Directory: "/opt/repo"}},
	}
	if got := ResolveSupervisorPlacement(in); got.Machine != "hub" || got.Directory != "/srv/repository" {
		t.Fatalf("mapped repository placement = %+v", got)
	}
	in.Machine = "desk"
	if got := ResolveSupervisorPlacement(in); got.Machine != "desk" || got.Directory != "/work/desk/project" {
		t.Fatalf("explicit machine placement = %+v", got)
	}
	in.Directory = "/opt/owner-selection"
	if got := ResolveSupervisorPlacement(in); got.Machine != "desk" || got.Directory != in.Directory {
		t.Fatalf("explicit placement = %+v", got)
	}
}
