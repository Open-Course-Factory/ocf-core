package auth_tests

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"soli/formations/src/auth/dto"
	apiErrors "soli/formations/src/auth/errors"
	"soli/formations/src/auth/models"
	"soli/formations/src/auth/routes/passwordResetRoutes"
	userController "soli/formations/src/auth/routes/usersRoutes"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// weakPasswords holds one password per way the rule refuses: too short
// (the old binding tag caught this one first) and long enough but missing
// an uppercase letter or a digit.
var weakPasswords = map[string]string{
	"too short":         "Short1",
	"without uppercase": "long-enough-1",
	"without digit":     "Long-enough-",
}

func TestResetPassword_WeakPassword_RefusedWithStableCodeAndTokenKept(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.PasswordResetToken{}))
	const token = "valid-reset-token-0123456789"
	require.NoError(t, db.Create(&models.PasswordResetToken{
		UserID: "user-a", Token: token, ExpiresAt: time.Now().Add(time.Hour),
	}).Error)

	router := gin.New()
	router.POST("/password-reset/confirm", passwordResetRoutes.NewPasswordResetController(db).ResetPassword)

	for name, password := range weakPasswords {
		t.Run(name, func(t *testing.T) {
			body, _ := json.Marshal(dto.ResetPasswordInput{Token: token, NewPassword: password})
			req := httptest.NewRequest(http.MethodPost, "/password-reset/confirm", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			assert.Equal(t, http.StatusBadRequest, w.Code)
			var got dto.PasswordResetResponse
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
			assert.Equal(t, "password_too_weak", got.Message)
		})
	}

	var stored models.PasswordResetToken
	require.NoError(t, db.Where("token = ?", token).First(&stored).Error)
	assert.Nil(t, stored.UsedAt, "a refused password must leave the reset link usable")
}

// Both settings paths must answer before the service reaches Casdoor, which
// no unit test can reach: a refusal here can only come from the rule.
func TestSettingsPasswordChanges_WeakPassword_RefusedWithStableCode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	controller := userController.NewUserController()
	handlers := map[string]gin.HandlerFunc{
		"change":        controller.ChangePassword,
		"forced change": controller.ForceChangePassword,
	}

	for handlerName, handler := range handlers {
		for name, password := range weakPasswords {
			t.Run(handlerName+"/"+name, func(t *testing.T) {
				body, _ := json.Marshal(map[string]string{
					"current_password": "Old-password-1",
					"new_password":     password,
					"confirm_password": password,
				})
				w := httptest.NewRecorder()
				ctx, _ := gin.CreateTestContext(w)
				ctx.Set("userId", "user-a")
				ctx.Request = httptest.NewRequest(http.MethodPost, "/users/me/password", bytes.NewReader(body))
				ctx.Request.Header.Set("Content-Type", "application/json")

				handler(ctx)

				assert.Equal(t, http.StatusBadRequest, w.Code)
				var got map[string]string
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
				assert.Equal(t, "password_too_weak", got["error"])
			})
		}
	}
}

func TestRegistration_WeakPassword_RefusedWithStableCode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for name, password := range weakPasswords {
		t.Run(name, func(t *testing.T) {
			body, _ := json.Marshal(dto.CreateUserInput{
				DisplayName:   "New Learner",
				Email:         "newlearner@example.com",
				Password:      password,
				LastName:      "Learner",
				FirstName:     "New",
				TosAcceptedAt: time.Now().UTC().Format(time.RFC3339),
				TosVersion:    "2026-01-01",
			})
			w := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(w)
			ctx.Request = httptest.NewRequest(http.MethodPost, "/users", bytes.NewReader(body))
			ctx.Request.Header.Set("Content-Type", "application/json")

			userController.NewUserController().AddUser(ctx)

			assert.Equal(t, http.StatusBadRequest, w.Code)
			var got apiErrors.APIError
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
			assert.Equal(t, "password_too_weak", got.ErrorMessage)
		})
	}
}
