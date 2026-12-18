package store

import (
	"database/sql"
	"strings"
)

// Project is one thing being built, in one git repo (TQ-39).
type Project struct {
	ID           int64
	Name         string
	RepoURL      string
	BaseBranch   string
	TestApproach string
	// BreakdownChecklist is what a good breakdown must meet (TQ-39). It
	// may be empty.
	BreakdownChecklist string
	// TestCommand runs all automatic tests (RQ-30). It is set apart from
	// the other fields, with history; see SetTestCommand.
	TestCommand string
	CreatedAt   string
}

func (p *Project) validate() error {
	p.Name = strings.TrimSpace(p.Name)
	p.RepoURL = strings.TrimSpace(p.RepoURL)
	p.BaseBranch = strings.TrimSpace(p.BaseBranch)
	p.TestApproach = strings.TrimSpace(p.TestApproach)
	p.BreakdownChecklist = strings.TrimSpace(p.BreakdownChecklist)
	var problems []string
	if p.Name == "" {
		problems = append(problems, "name is required")
	}
	if p.RepoURL == "" {
		problems = append(problems, "git repo URL is required")
	}
	if p.BaseBranch == "" {
		problems = append(problems, "base branch is required")
	}
	if p.TestApproach == "" {
		problems = append(problems, "test approach is required")
	}
	if len(problems) > 0 {
		return &ValidationError{Problems: problems}
	}
	return nil
}

// CreateProject saves a new project and returns its ID.
func (s *Store) CreateProject(p Project) (int64, error) {
	if err := p.validate(); err != nil {
		return 0, err
	}
	var id int64
	err := s.write(func(tx *sql.Tx) error {
		res, err := tx.Exec(`INSERT INTO projects(name, repo_url, base_branch, test_approach, breakdown_checklist, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			p.Name, p.RepoURL, p.BaseBranch, p.TestApproach, p.BreakdownChecklist, ts(s.Now()))
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		return err
	})
	return id, err
}

// UpdateProject saves changed project fields.
func (s *Store) UpdateProject(p Project) error {
	if err := p.validate(); err != nil {
		return err
	}
	return s.write(func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE projects SET name = ?, repo_url = ?, base_branch = ?, test_approach = ?, breakdown_checklist = ? WHERE id = ?`,
			p.Name, p.RepoURL, p.BaseBranch, p.TestApproach, p.BreakdownChecklist, p.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

const projectCols = `id, name, repo_url, base_branch, test_approach, breakdown_checklist, test_command, created_at`

func scanProject(row interface{ Scan(...any) error }) (Project, error) {
	var p Project
	err := row.Scan(&p.ID, &p.Name, &p.RepoURL, &p.BaseBranch, &p.TestApproach, &p.BreakdownChecklist, &p.TestCommand, &p.CreatedAt)
	return p, err
}

// Project returns one project, or ErrNotFound.
func (s *Store) Project(id int64) (Project, error) {
	return projectByID(s.db, id)
}

func projectByID(q querier, id int64) (Project, error) {
	p, err := scanProject(q.QueryRow(`SELECT `+projectCols+` FROM projects WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return Project{}, ErrNotFound
	}
	return p, err
}

// Projects returns all projects by name.
func (s *Store) Projects() ([]Project, error) {
	rows, err := s.db.Query(`SELECT ` + projectCols + ` FROM projects ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Project
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
