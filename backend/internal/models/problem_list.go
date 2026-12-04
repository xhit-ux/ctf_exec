package models

type ProblemListQuery struct {
	UserID     string
	Keyword    string
	Category   string
	Difficulty string
	Type       string
	Tag        string
	Solved     *bool
	Locked     *bool
	Sort       string
	Page       int
	PageSize   int
}

type ProblemSummary struct {
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	Category      string   `json:"category"`
	Difficulty    string   `json:"difficulty"`
	Type          string   `json:"type"`
	PlatformScore int      `json:"platform_score"`
	Tags          []string `json:"tags"`
	IsSolved      bool     `json:"is_solved"`
	IsLocked      bool     `json:"is_locked"`
	SolvesCount   int      `json:"solves_count"`
}

type ProblemListPage struct {
	Items      []ProblemSummary `json:"items"`
	Total      int              `json:"total"`
	Page       int              `json:"page"`
	PageSize   int              `json:"page_size"`
	TotalPages int              `json:"total_pages"`
}
