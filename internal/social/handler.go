package social

// Handler serves social HTTP endpoints.
type Handler struct {
	service *Service
}

// NewHandler creates a social handler using the supplied service.
func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}
