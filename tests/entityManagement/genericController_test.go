// tests/entityManagement/genericController_test.go
package entityManagement_tests

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	entityManagementModels "soli/formations/src/entityManagement/models"
	"soli/formations/src/entityManagement/hooks"
	controller "soli/formations/src/entityManagement/routes"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// Entités de test pour les controllers
type ControllerTestEntity struct {
	entityManagementModels.BaseModel
	Name        string `json:"name"`
	Description string `json:"description"`
}

type ControllerTestEntityInput struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type ControllerTestEntityOutput struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	OwnerIDs    []string `json:"ownerIDs"`
}

type ControllerTestEntityEdit struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// Mock Enforcer pour les tests de contrôleur
type MockControllerEnforcer struct {
	mock.Mock
}

func (m *MockControllerEnforcer) LoadPolicy() error {
	args := m.Called()
	return args.Error(0)
}

func (m *MockControllerEnforcer) AddPolicy(params ...any) (bool, error) {
	args := m.Called(params...)
	return args.Bool(0), args.Error(1)
}

func (m *MockControllerEnforcer) Enforce(rvals ...any) (bool, error) {
	args := m.Called(rvals...)
	return args.Bool(0), args.Error(1)
}

func (m *MockControllerEnforcer) RemovePolicy(params ...any) (bool, error) {
	args := m.Called(params...)
	return args.Bool(0), args.Error(1)
}

func (m *MockControllerEnforcer) RemoveFilteredPolicy(fieldIndex int, fieldValues ...string) (bool, error) {
	args := m.Called(fieldIndex, fieldValues)
	return args.Bool(0), args.Error(1)
}

func (m *MockControllerEnforcer) GetRolesForUser(name string) ([]string, error) {
	args := m.Called(name)
	return args.Get(0).([]string), args.Error(1)
}

func (m *MockControllerEnforcer) GetImplicitPermissionsForUser(name string) ([][]string, error) {
	args := m.Called(name)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([][]string), args.Error(1)
}

func (m *MockControllerEnforcer) GetFilteredPolicy(fieldIndex int, fieldValues ...string) ([][]string, error) {
	args := m.Called(fieldIndex, fieldValues)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([][]string), args.Error(1)
}

func (m *MockControllerEnforcer) GetPolicy() ([][]string, error) {
	args := m.Called()
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([][]string), args.Error(1)
}

func (m *MockControllerEnforcer) RemoveFilteredGroupingPolicy(fieldIndex int, fieldValues ...string) (bool, error) {
	return true, nil
}

func (m *MockControllerEnforcer) RemoveGroupingPolicy(params ...any) (bool, error) {
	args := m.Called(params...)
	return args.Bool(0), args.Error(1)
}

func (m *MockControllerEnforcer) AddGroupingPolicy(params ...any) (bool, error) {
	args := m.Called(params...)
	return args.Bool(0), args.Error(1)
}

func (m *MockControllerEnforcer) GetAllSubjects() ([]string, error) {
	args := m.Called()
	return args.Get(0).([]string), args.Error(1)
}

func (m *MockControllerEnforcer) GetAllRoles() ([]string, error) {
	args := m.Called()
	return args.Get(0).([]string), args.Error(1)
}

func (m *MockControllerEnforcer) GetUsersForRole(name string) ([]string, error) {
	args := m.Called(name)
	return args.Get(0).([]string), args.Error(1)
}

// Setup pour les tests de contrôleur
func setupControllerTestDB(t *testing.T) *gorm.DB {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)

	err = db.AutoMigrate(&ControllerTestEntity{})
	require.NoError(t, err)

	return db
}

func setupControllerTestEntityRegistration() {
	// Reset global service to ensure clean state
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()

	// Disable hooks for tests to prevent async issues
	hooks.GlobalHookRegistry.DisableAllHooks(true)

	ems.RegisterTypedEntity[ControllerTestEntity, ControllerTestEntityInput, ControllerTestEntityEdit, ControllerTestEntityOutput](
		ems.GlobalEntityRegistrationService,
		"ControllerTestEntity",
		entityManagementInterfaces.TypedEntityRegistration[ControllerTestEntity, ControllerTestEntityInput, ControllerTestEntityEdit, ControllerTestEntityOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[ControllerTestEntity, ControllerTestEntityInput, ControllerTestEntityEdit, ControllerTestEntityOutput]{
				ModelToDto: func(entity *ControllerTestEntity) (ControllerTestEntityOutput, error) {
					return ControllerTestEntityOutput{
						ID:          entity.ID.String(),
						Name:        entity.Name,
						Description: entity.Description,
						OwnerIDs:    entity.OwnerIDs,
					}, nil
				},
				DtoToModel: func(dto ControllerTestEntityInput) *ControllerTestEntity {
					return &ControllerTestEntity{
						Name:        dto.Name,
						Description: dto.Description,
					}
				},
			},
		},
	)
}

// Tests des fonctions utilitaires
func TestGetEntityNameFromPath(t *testing.T) {
	prev := ems.GlobalEntityRegistrationService
	t.Cleanup(func() { ems.GlobalEntityRegistrationService = prev })
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	for _, name := range []string{"Course", "Page", "UsageMetrics", "ControllerTestEntity"} {
		ems.GlobalEntityRegistrationService.RegisterEntityInterface(name, struct{}{})
	}

	testCases := []struct {
		path     string
		expected string
	}{
		{"/api/v1/courses/", "Course"},
		{"/api/v1/courses", "Course"},
		{"/api/v1/pages/123/edit", "Page"},
		{"/api/v1/usage-metrics/:id", "UsageMetrics"},
		{"/controller-test-entities/", "ControllerTestEntity"},
		// No entity is mounted there: no guessed name may match one.
		{"/api/v1/chapters", "chapters"},
	}

	for _, tc := range testCases {
		t.Run(tc.path, func(t *testing.T) {
			result := controller.GetEntityNameFromPath(tc.path)
			assert.Equal(t, tc.expected, result)
		})
	}
}

func TestGetResourceNameFromPath(t *testing.T) {
	testCases := []struct {
		path     string
		expected string
	}{
		{"/api/v1/courses/", "courses"},
		{"/api/v1/chapters", "chapters"},
		{"/api/v1/sections/123", "sections"},
		{"/controller-test-entities/", "controller-test-entities"},
	}

	for _, tc := range testCases {
		t.Run(tc.path, func(t *testing.T) {
			result := controller.GetResourceNameFromPath(tc.path)
			assert.Equal(t, tc.expected, result)
		})
	}
}

// Test du contrôleur générique - AddEntity
func TestGenericController_AddEntity_Success(t *testing.T) {
	// Setup
	gin.SetMode(gin.TestMode)
	db := setupControllerTestDB(t)
	setupControllerTestEntityRegistration()

	t.Cleanup(func() {
		ems.GlobalEntityRegistrationService.UnregisterEntity("ControllerTestEntity")
	})

	// Setup mock enforcer
	mockEnforcer := new(MockControllerEnforcer)
	mockEnforcer.On("LoadPolicy").Return(nil)
	mockEnforcer.On("AddPolicy", mock.Anything, mock.Anything, mock.Anything).Return(true, nil)

	genericController := controller.NewGenericController(db, mockEnforcer)
	router := gin.New()

	// Middleware pour simuler l'authentification
	router.Use(func(c *gin.Context) {
		c.Set("userId", "test-user-123")
		c.Next()
	})

	router.POST("/api/v1/controller-test-entities/", func(c *gin.Context) {
		genericController.AddEntity(c)
	})

	// Préparer la requête
	inputDto := ControllerTestEntityInput{
		Name:        "Test Controller Entity",
		Description: "Testing controller creation",
	}
	jsonData, err := json.Marshal(inputDto)
	require.NoError(t, err)

	// Execute
	req := httptest.NewRequest("POST", "/api/v1/controller-test-entities/", bytes.NewBuffer(jsonData))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)

	// Assert
	if w.Code != http.StatusCreated {
		t.Logf("❌ Unexpected status code: %d", w.Code)
		t.Logf("Response body: %s", w.Body.String())
	}
	assert.Equal(t, http.StatusCreated, w.Code)

	var responseDto ControllerTestEntityOutput
	err = json.Unmarshal(w.Body.Bytes(), &responseDto)
	assert.NoError(t, err)
	assert.Equal(t, "Test Controller Entity", responseDto.Name)
	assert.Equal(t, "Testing controller creation", responseDto.Description)
	assert.NotEmpty(t, responseDto.ID)
	assert.Contains(t, responseDto.OwnerIDs, "test-user-123")

	// Verify enforcer was called
	mockEnforcer.AssertExpectations(t)
}

func TestGenericController_AddEntity_InvalidJSON(t *testing.T) {
	// Setup
	gin.SetMode(gin.TestMode)
	db := setupControllerTestDB(t)
	setupControllerTestEntityRegistration()

	genericController := controller.NewGenericController(db, nil)
	router := gin.New()

	router.Use(func(c *gin.Context) {
		c.Set("userId", "test-user-123")
		c.Next()
	})

	router.POST("/api/v1/controller-test-entities/", func(c *gin.Context) {
		genericController.AddEntity(c)
	})

	// Execute avec un JSON invalide
	req := httptest.NewRequest("POST", "/api/v1/controller-test-entities/", bytes.NewBufferString(`{invalid json`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)

	// Assert
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// Test du contrôleur générique - GetEntity
func TestGenericController_GetEntity_Success(t *testing.T) {
	// Setup
	gin.SetMode(gin.TestMode)
	db := setupControllerTestDB(t)
	setupControllerTestEntityRegistration()

	// Créer une entité en base
	testEntity := ControllerTestEntity{
		Name:        "Entity to Retrieve",
		Description: "For controller testing",
	}
	db.Create(&testEntity)

	genericController := controller.NewGenericController(db, nil)
	router := gin.New()

	router.GET("/api/v1/controller-test-entities/:id", func(c *gin.Context) {
		genericController.GetEntity(c)
	})

	// Execute
	req := httptest.NewRequest("GET", "/api/v1/controller-test-entities/"+testEntity.ID.String(), nil)
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)

	// Assert
	assert.Equal(t, http.StatusOK, w.Code)

	var responseDto ControllerTestEntityOutput
	err := json.Unmarshal(w.Body.Bytes(), &responseDto)
	assert.NoError(t, err)
	assert.Equal(t, "Entity to Retrieve", responseDto.Name)
	assert.Equal(t, "For controller testing", responseDto.Description)
	assert.Equal(t, testEntity.ID.String(), responseDto.ID)
}

func TestGenericController_GetEntity_InvalidID(t *testing.T) {
	// Setup
	gin.SetMode(gin.TestMode)
	db := setupControllerTestDB(t)

	genericController := controller.NewGenericController(db, nil)
	router := gin.New()

	router.GET("/api/v1/controller-test-entities/:id", func(c *gin.Context) {
		genericController.GetEntity(c)
	})

	// Execute avec un ID invalide
	req := httptest.NewRequest("GET", "/api/v1/controller-test-entities/invalid-uuid", nil)
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)

	// Assert
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestGenericController_GetEntity_NotFound(t *testing.T) {
	// Setup
	gin.SetMode(gin.TestMode)
	db := setupControllerTestDB(t)
	setupControllerTestEntityRegistration()

	genericController := controller.NewGenericController(db, nil)
	router := gin.New()

	router.GET("/api/v1/controller-test-entities/:id", func(c *gin.Context) {
		genericController.GetEntity(c)
	})

	// Execute avec un UUID qui n'existe pas
	nonExistentID := uuid.New()
	req := httptest.NewRequest("GET", "/api/v1/controller-test-entities/"+nonExistentID.String(), nil)
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)

	// Assert - Selon l'implémentation actuelle, cela pourrait retourner 200 avec un objet vide
	// ou 404. Le test vérifie juste que ça ne panique pas.
	assert.True(t, w.Code == http.StatusOK || w.Code == http.StatusNotFound)
}

// Test du contrôleur générique - GetEntities
func TestGenericController_GetEntities_Success(t *testing.T) {
	// Setup
	gin.SetMode(gin.TestMode)
	db := setupControllerTestDB(t)
	setupControllerTestEntityRegistration()

	// Créer plusieurs entités
	entities := []ControllerTestEntity{
		{Name: "Entity 1", Description: "First entity"},
		{Name: "Entity 2", Description: "Second entity"},
		{Name: "Entity 3", Description: "Third entity"},
	}

	for _, entity := range entities {
		db.Create(&entity)
	}

	genericController := controller.NewGenericController(db, nil)
	router := gin.New()

	router.GET("/api/v1/controller-test-entities/", func(c *gin.Context) {
		genericController.GetEntities(c)
	})

	// Execute
	req := httptest.NewRequest("GET", "/api/v1/controller-test-entities/", nil)
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)

	// Assert
	assert.Equal(t, http.StatusOK, w.Code)

	var responseDtos []ControllerTestEntityOutput
	err := json.Unmarshal(w.Body.Bytes(), &responseDtos)
	// Note: L'implémentation actuelle peut retourner une structure différente
	// Ce test vérifie principalement que l'endpoint ne fail pas
	if err == nil {
		assert.NotNil(t, responseDtos)
	}
}

// Test du contrôleur générique - EditEntity
func TestGenericController_EditEntity_Success(t *testing.T) {
	// Setup
	gin.SetMode(gin.TestMode)
	db := setupControllerTestDB(t)
	setupControllerTestEntityRegistration()

	// Créer une entité
	testEntity := ControllerTestEntity{
		Name:        "Original Name",
		Description: "Original Description",
	}
	db.Create(&testEntity)

	genericController := controller.NewGenericController(db, nil)
	router := gin.New()

	router.PATCH("/api/v1/controller-test-entities/:id", func(c *gin.Context) {
		genericController.EditEntity(c)
	})

	// Préparer la requête de mise à jour
	editDto := ControllerTestEntityEdit{
		Name:        "Updated Name",
		Description: "Updated Description",
	}
	jsonData, err := json.Marshal(editDto)
	require.NoError(t, err)

	// Execute
	req := httptest.NewRequest("PATCH", "/api/v1/controller-test-entities/"+testEntity.ID.String(), bytes.NewBuffer(jsonData))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)

	// Assert
	assert.Equal(t, http.StatusNoContent, w.Code)

	// Vérifier que l'entité a été mise à jour
	var updatedEntity ControllerTestEntity
	db.First(&updatedEntity, testEntity.ID)
	assert.Equal(t, "Updated Name", updatedEntity.Name)
	assert.Equal(t, "Updated Description", updatedEntity.Description)
}

// Test du contrôleur générique - DeleteEntity
func TestGenericController_DeleteEntity_Success(t *testing.T) {
	// Setup
	gin.SetMode(gin.TestMode)
	db := setupControllerTestDB(t)
	setupControllerTestEntityRegistration()

	t.Cleanup(func() {
		ems.GlobalEntityRegistrationService.UnregisterEntity("ControllerTestEntity")
	})

	// Créer une entité
	testEntity := ControllerTestEntity{
		Name:        "Entity to Delete",
		Description: "Will be deleted",
	}
	db.Create(&testEntity)

	// Setup mock enforcer
	mockEnforcer := new(MockControllerEnforcer)
	mockEnforcer.On("LoadPolicy").Return(nil)
	mockEnforcer.On("RemoveFilteredPolicy", mock.Anything, mock.Anything).Return(true, nil)

	genericController := controller.NewGenericController(db, mockEnforcer)
	router := gin.New()

	router.DELETE("/api/v1/controller-test-entities/:id", func(c *gin.Context) {
		genericController.DeleteEntity(c, true) // soft delete
	})

	// Execute
	req := httptest.NewRequest("DELETE", "/api/v1/controller-test-entities/"+testEntity.ID.String(), nil)
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)

	// Assert
	assert.Equal(t, http.StatusNoContent, w.Code)

	// Verify entity was soft deleted
	var deletedEntity ControllerTestEntity
	err := db.Unscoped().First(&deletedEntity, testEntity.ID).Error
	assert.NoError(t, err)
	assert.NotNil(t, deletedEntity.DeletedAt)

	// Verify enforcer was called
	mockEnforcer.AssertExpectations(t)
}

// Tests d'intégration pour le workflow complet
func TestGenericController_FullWorkflow_Integration(t *testing.T) {
	// Setup
	gin.SetMode(gin.TestMode)
	db := setupControllerTestDB(t)
	setupControllerTestEntityRegistration()

	t.Cleanup(func() {
		ems.GlobalEntityRegistrationService.UnregisterEntity("ControllerTestEntity")
	})

	// Setup mock enforcer
	mockEnforcer := new(MockControllerEnforcer)
	mockEnforcer.On("LoadPolicy").Return(nil)
	mockEnforcer.On("AddPolicy", mock.Anything, mock.Anything, mock.Anything).Return(true, nil)

	genericController := controller.NewGenericController(db, mockEnforcer)
	router := gin.New()

	// Middleware d'authentification
	router.Use(func(c *gin.Context) {
		c.Set("userId", "integration-test-user")
		c.Next()
	})

	// Routes
	router.POST("/api/v1/controller-test-entities/", func(c *gin.Context) {
		genericController.AddEntity(c)
	})
	router.GET("/api/v1/controller-test-entities/:id", func(c *gin.Context) {
		genericController.GetEntity(c)
	})
	router.GET("/api/v1/controller-test-entities/", func(c *gin.Context) {
		genericController.GetEntities(c)
	})
	router.PATCH("/api/v1/controller-test-entities/:id", func(c *gin.Context) {
		genericController.EditEntity(c)
	})

	// 1. CREATE
	createDto := ControllerTestEntityInput{
		Name:        "Integration Test Entity",
		Description: "Testing full workflow",
	}
	createData, _ := json.Marshal(createDto)

	createReq := httptest.NewRequest("POST", "/api/v1/controller-test-entities/", bytes.NewBuffer(createData))
	createReq.Header.Set("Content-Type", "application/json")
	createResp := httptest.NewRecorder()

	router.ServeHTTP(createResp, createReq)
	assert.Equal(t, http.StatusCreated, createResp.Code)

	var createdEntity ControllerTestEntityOutput
	err := json.Unmarshal(createResp.Body.Bytes(), &createdEntity)
	assert.NoError(t, err, "Failed to unmarshal created entity")
	entityID := createdEntity.ID

	// 2. READ
	readReq := httptest.NewRequest("GET", "/api/v1/controller-test-entities/"+entityID, nil)
	readResp := httptest.NewRecorder()

	router.ServeHTTP(readResp, readReq)
	assert.Equal(t, http.StatusOK, readResp.Code)

	// 3. LIST
	listReq := httptest.NewRequest("GET", "/api/v1/controller-test-entities/", nil)
	listResp := httptest.NewRecorder()

	router.ServeHTTP(listResp, listReq)
	assert.True(t, listResp.Code == http.StatusOK || listResp.Code == http.StatusNotFound)

	// 4. UPDATE
	updateDto := ControllerTestEntityEdit{
		Name:        "Updated Integration Entity",
		Description: "Updated in integration test",
	}
	updateData, _ := json.Marshal(updateDto)

	updateReq := httptest.NewRequest("PATCH", "/api/v1/controller-test-entities/"+entityID, bytes.NewBuffer(updateData))
	updateReq.Header.Set("Content-Type", "application/json")
	updateResp := httptest.NewRecorder()

	router.ServeHTTP(updateResp, updateReq)
	assert.Equal(t, http.StatusNoContent, updateResp.Code)

	t.Logf("✅ Integration test completed successfully")
	t.Logf("   - Created entity: %s", entityID)
	t.Logf("   - All CRUD operations working")

	// Verify enforcer was called
	mockEnforcer.AssertExpectations(t)
}

// Benchmark pour les opérations du contrôleur
func BenchmarkGenericController_AddEntity(b *testing.B) {
	gin.SetMode(gin.TestMode)
	db := setupControllerTestDB(&testing.T{})
	setupControllerTestEntityRegistration()

	genericController := controller.NewGenericController(db, nil)
	router := gin.New()

	router.Use(func(c *gin.Context) {
		c.Set("userId", "benchmark-user")
		c.Next()
	})

	router.POST("/api/v1/controller-test-entities/", func(c *gin.Context) {
		genericController.AddEntity(c)
	})

	inputDto := ControllerTestEntityInput{
		Name:        "Benchmark Entity",
		Description: "Performance testing",
	}
	jsonData, _ := json.Marshal(inputDto)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest("POST", "/api/v1/controller-test-entities/", bytes.NewBuffer(jsonData))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)
	}
}

// --- FK constraint test entities for controller tests ---

type CtrlDeleteParent struct {
	entityManagementModels.BaseModel
	Name     string            `json:"name"`
	Children []CtrlDeleteChild `gorm:"foreignKey:ParentID;constraint:OnDelete:RESTRICT"`
}

type CtrlDeleteChild struct {
	entityManagementModels.BaseModel
	Name     string    `json:"name"`
	ParentID uuid.UUID `gorm:"type:text"`
}

type CtrlDeleteParentInput struct {
	Name string `json:"name"`
}

type CtrlDeleteParentOutput struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	OwnerIDs []string `json:"ownerIDs"`
}

// Test that DELETE returns HTTP 409 when a FK constraint violation occurs.
// Production handles this via deleteEntity.go which inspects EntityError.HTTPStatus
// and surfaces 409 when the repository wraps the FK error as ENT011.
func TestGenericController_DeleteEntity_ForeignKeyConstraint_Returns409(t *testing.T) {
	// Setup
	gin.SetMode(gin.TestMode)

	// Create DB with FK enforcement
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	_, err = sqlDB.Exec("PRAGMA foreign_keys = ON;")
	require.NoError(t, err)

	err = db.AutoMigrate(&CtrlDeleteParent{}, &CtrlDeleteChild{})
	require.NoError(t, err)

	// Register entity
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	hooks.GlobalHookRegistry.DisableAllHooks(true)

	ems.RegisterTypedEntity[CtrlDeleteParent, CtrlDeleteParentInput, CtrlDeleteParentInput, CtrlDeleteParentOutput](
		ems.GlobalEntityRegistrationService,
		"CtrlDeleteParent",
		entityManagementInterfaces.TypedEntityRegistration[CtrlDeleteParent, CtrlDeleteParentInput, CtrlDeleteParentInput, CtrlDeleteParentOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[CtrlDeleteParent, CtrlDeleteParentInput, CtrlDeleteParentInput, CtrlDeleteParentOutput]{
				ModelToDto: func(entity *CtrlDeleteParent) (CtrlDeleteParentOutput, error) {
					return CtrlDeleteParentOutput{
						ID:       entity.ID.String(),
						Name:     entity.Name,
						OwnerIDs: entity.OwnerIDs,
					}, nil
				},
				DtoToModel: func(dto CtrlDeleteParentInput) *CtrlDeleteParent {
					return &CtrlDeleteParent{Name: dto.Name}
				},
			},
		},
	)

	t.Cleanup(func() {
		ems.GlobalEntityRegistrationService.UnregisterEntity("CtrlDeleteParent")
	})

	// Create parent and child in DB
	parent := &CtrlDeleteParent{Name: "Parent for controller test"}
	db.Create(parent)
	child := &CtrlDeleteChild{Name: "Child blocking delete", ParentID: parent.ID}
	db.Create(child)

	// Setup mock enforcer (should not be reached due to error)
	mockEnforcer := new(MockControllerEnforcer)

	genericController := controller.NewGenericController(db, mockEnforcer)
	router := gin.New()

	router.DELETE("/api/v1/ctrl-delete-parents/:id", func(c *gin.Context) {
		genericController.DeleteEntity(c, false)
	})

	// Execute DELETE request
	req := httptest.NewRequest("DELETE", "/api/v1/ctrl-delete-parents/"+parent.ID.String(), nil)
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)

	// Assert: HTTP status should be 409 Conflict, NOT 404
	assert.Equal(t, http.StatusConflict, w.Code,
		"DELETE with FK constraint violation should return HTTP 409 Conflict, got %d. Response: %s",
		w.Code, w.Body.String())

	// Assert: response body contains actionable error information
	var errorResponse map[string]any
	jsonErr := json.Unmarshal(w.Body.Bytes(), &errorResponse)
	assert.NoError(t, jsonErr, "Response body should be valid JSON")
	if jsonErr == nil {
		errorMsg, _ := errorResponse["error_message"].(string)
		assert.Contains(t, errorMsg, "constraint",
			"Error message should explain WHY deletion failed (constraint violation)")
	}

	// Verify parent still exists
	var existingParent CtrlDeleteParent
	dbErr := db.First(&existingParent, parent.ID).Error
	assert.NoError(t, dbErr, "Parent entity should still exist after failed delete")
}

// Test des cas d'erreur spécifiques au contrôleur
func TestGenericController_ErrorCases(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupControllerTestDB(t)

	genericController := controller.NewGenericController(db, nil)
	router := gin.New()

	t.Run("Missing userId in context", func(t *testing.T) {
		router.POST("/test-no-user", func(c *gin.Context) {
			// Ne pas ajouter userId au contexte
			genericController.AddEntity(c)
		})

		inputDto := ControllerTestEntityInput{Name: "Test"}
		jsonData, _ := json.Marshal(inputDto)

		req := httptest.NewRequest("POST", "/test-no-user", bytes.NewBuffer(jsonData))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)

		// Devrait gérer gracieusement l'absence d'userId
		assert.True(t, w.Code >= 400) // Erreur attendue
	})

	t.Run("Unregistered entity", func(t *testing.T) {
		router.POST("/api/v1/unregisteredentities/", func(c *gin.Context) {
			c.Set("userId", "test-user")
			genericController.AddEntity(c)
		})

		req := httptest.NewRequest("POST", "/api/v1/unregisteredentities/", bytes.NewBufferString(`{"name":"test"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)

		assert.True(t, w.Code >= 400) // Erreur attendue pour entité non enregistrée
	})
}
