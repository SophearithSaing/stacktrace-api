package social

// Service manages social interactions.
type Service struct {
	repo *Repository
}

// NewService creates a social service with its repository.
func NewService(repo *Repository) *Service {
	return &Service{repo: repo}
}
