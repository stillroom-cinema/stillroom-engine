package service

import (
	"context"
	"strings"

	"github.com/go-playground/validator/v10"
	"github.com/stillroom-cinema/stillroom-engine/internal/repository"
	"github.com/stillroom-cinema/stillroom-engine/internal/types"
	"golang.org/x/crypto/bcrypt"
)

type AdminService struct {
	userRepo repository.UserRepository
}

func NewAdminService(userRepo repository.UserRepository) *AdminService {
	return &AdminService{
		userRepo: userRepo,
	}
}

func (asr *AdminService) BootstrapAdmin(ctx context.Context, user *types.RegisterRequest) error {
	user.Email = strings.TrimSpace(user.Email)
	user.Username = strings.TrimSpace(user.Username)

	if err := validator.New().Struct(user); err != nil {
		return err
	}

	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(user.Password), bcrypt.DefaultCost)

	if err != nil {
		return err
	}

	user.Password = string(hashedPassword)
	err = asr.userRepo.CreateInitialAdmin(ctx, user)
	if err != nil {
		return err
	}
	return nil
}
