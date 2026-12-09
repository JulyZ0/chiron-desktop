package auth

import "context"

type User struct {
	ID       string `json:"id"`
	Email    string `json:"email"`
	Name     string `json:"name"`
	Role     string `json:"role"`
	TenantID int16  `json:"tenant_id"`
}

type AuthService interface {
	GetUser(ctx context.Context, userID string) (*User, error)

	GetUserByEmail(ctx context.Context, email string, tenantID int16) (*User, error)

	ValidateToken(ctx context.Context, token string) (*Claims, error)

	UpdateUser(ctx context.Context, user *User) error

	DeleteUser(ctx context.Context, userID string) error

	ListUsers(ctx context.Context, tenantID int16) ([]User, error)
}
