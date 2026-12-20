package store

import "testing"

// RL-31: the newest base branch commit for a human result is never a merge
// that went back to review: that commit is only on the epic branch.
func TestR12_LastMergeCommitSkipsReview(t *testing.T) {
	s := openTestStore(t)
	for _, q := range []string{
		`INSERT INTO workers(id, name, token_hash, created_at) VALUES (1, 'W', 'x', '2026-12-20T00:00:00.000Z')`,
		`INSERT INTO projects(id, name, repo_url, base_branch, test_approach, created_at) VALUES (1, 'p', 'git@x:y', 'main', 't', '2026-12-20T00:00:00.000Z')`,
		`INSERT INTO tasks(id, kind, project_id, state, created_at) VALUES (1, 'merge', 1, 'done', '2026-12-20T00:00:00.000Z'), (2, 'merge', 1, 'done', '2026-12-20T00:00:00.000Z')`,
		`INSERT INTO runs(task_id, worker_id, slot, started_at, lease_end, ended_at, outcome, commit_sha, review) VALUES
			(1, 1, 'work', '2026-12-20T01:00:00.000Z', '2026-12-20T02:00:00.000Z', '2026-12-20T01:10:00.000Z', 'success', 'onmain1', ''),
			(2, 1, 'work', '2026-12-20T03:00:00.000Z', '2026-12-20T04:00:00.000Z', '2026-12-20T03:10:00.000Z', 'success', 'onepic1', 'Back to review')`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if c, err := lastMergeCommit(s.db, 1); err != nil || c != "onmain1" {
		t.Fatalf("last merge commit %q %v", c, err)
	}
}
