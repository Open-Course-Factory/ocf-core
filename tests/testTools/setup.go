package test_tools

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"soli/formations/src/auth/casdoor"
	"soli/formations/src/auth/dto"
	"soli/formations/src/auth/services"
	coursesDto "soli/formations/src/courses/dto"
	paymentServices "soli/formations/src/payment/services"
	"testing"
	"time"

	"github.com/casdoor/casdoor-go-sdk/casdoorsdk"

	_ "embed"

	sqldb "soli/formations/src/db"

	authModels "soli/formations/src/auth/models"
	courseModels "soli/formations/src/courses/models"
	baseModels "soli/formations/src/entityManagement/models"
	terminalModels "soli/formations/src/terminalTrainer/models"

	authRegistration "soli/formations/src/auth/entityRegistration"
	coursesRegistration "soli/formations/src/courses/entityRegistration"
	ems "soli/formations/src/entityManagement/entityManagementService"

	genericServices "soli/formations/src/entityManagement/services"
)

var groups []casdoorsdk.Group

func SetupTestDatabase() {
	_, b, _, _ := runtime.Caller(0)
	basePath := filepath.Dir(b) + "/../../"

	sqldb.InitDBConnection(basePath + ".env.test")
	sqldb.DB = sqldb.DB.Debug()

	// Run migrations FIRST before trying to delete
	sqldb.DB.AutoMigrate()
	sqldb.DB.AutoMigrate(&courseModels.Page{})
	sqldb.DB.AutoMigrate(&courseModels.Section{})
	sqldb.DB.AutoMigrate(&courseModels.Chapter{})
	sqldb.DB.AutoMigrate(&courseModels.Course{})
	sqldb.DB.AutoMigrate(&courseModels.Generation{})
	sqldb.DB.AutoMigrate(&courseModels.Session{})

	sqldb.DB.AutoMigrate(&authModels.SshKey{})

	sqldb.DB.AutoMigrate(&terminalModels.UserTerminalKey{})
	sqldb.DB.AutoMigrate(&terminalModels.Terminal{})

	// Now clean up existing test data
	sqldb.DB.Where("1 = 1").Unscoped().Delete(&courseModels.Page{})
	sqldb.DB.Where("1 = 1").Unscoped().Delete(&courseModels.Section{})
	sqldb.DB.Where("1 = 1").Unscoped().Delete(&courseModels.Chapter{})
	sqldb.DB.Where("1 = 1").Unscoped().Delete(&courseModels.Course{})
	sqldb.DB.Where("1 = 1").Unscoped().Delete(&courseModels.Session{})

	sqldb.DB.Where("1 = 1").Unscoped().Delete(&authModels.SshKey{})

	sqldb.DB.Where("1 = 1").Unscoped().Delete(&terminalModels.Terminal{})
	sqldb.DB.Where("1 = 1").Unscoped().Delete(&terminalModels.UserTerminalKey{})

}

func SetupCasdoor() {
	_, b, _, _ := runtime.Caller(0)
	basePath := filepath.Dir(b) + "/../../"
	casdoor.InitCasdoorConnection(basePath+"src/auth/casdoor/", ".env.test")
	casdoor.InitCasdoorEnforcer(sqldb.DB, basePath)
}

// SetupBasicRoles crée les rôles de base nécessaires AVANT la création des utilisateurs
func SetupBasicRoles() {
	orgName := os.Getenv("CASDOOR_ORGANIZATION_NAME")

	// Créer les rôles de base sans utilisateurs ni permissions
	basicRoles := []casdoorsdk.Role{
		{
			Owner:       orgName,
			Name:        "member",
			DisplayName: "Membre",
			IsEnabled:   true,
			Users:       []string{}, // Vide pour l'instant
		},
		{
			Owner:       orgName,
			Name:        "supervisor",
			DisplayName: "Responsables",
			IsEnabled:   true,
			Users:       []string{}, // Vide pour l'instant
		},
		{
			Owner:       orgName,
			Name:        "administrator",
			DisplayName: "Administrateurs",
			IsEnabled:   true,
			Users:       []string{}, // Vide pour l'instant
		},
	}

	for _, role := range basicRoles {
		existingRole, err := casdoorsdk.GetRole(role.Name)
		if err != nil || existingRole == nil {
			_, err := casdoorsdk.AddRole(&role)
			if err != nil {
				log.Printf("Erreur lors de la création du rôle de base %s: %v", role.Name, err)
			} else {
				log.Printf("Rôle de base créé: %s", role.Name)
			}
		} else {
			log.Printf("Rôle de base %s existe déjà", role.Name)
		}
	}
}

func SetupGroups() {

	groups = append(groups, casdoorsdk.Group{ParentId: os.Getenv("CASDOOR_ORGANIZATION_NAME"), Name: "classes", DisplayName: "Toutes les classes"})
	groups = append(groups, casdoorsdk.Group{ParentId: "classes", Name: "do_m1", DisplayName: "Dev Ops M1"})
	groups = append(groups, casdoorsdk.Group{ParentId: "classes", Name: "do_m2", DisplayName: "Dev Ops M2"})
	groups = append(groups, casdoorsdk.Group{ParentId: "do_m1", Name: "do_m1-classeA", DisplayName: "Groupe A"})
	groups = append(groups, casdoorsdk.Group{ParentId: "do_m1", Name: "do_m1-classeB", DisplayName: "Groupe B"})
	groups = append(groups, casdoorsdk.Group{ParentId: "do_m2", Name: "do_m2-classeA", DisplayName: "Groupe A"})
	groups = append(groups, casdoorsdk.Group{ParentId: "do_m2", Name: "do_m2-classeB", DisplayName: "Groupe B"})

	for _, group := range groups {
		_, err := casdoorsdk.AddGroup(&group)
		if err != nil {
			fmt.Println(err.Error())
		}
	}

}

// SetupRoles maintenant met à jour les rôles existants avec les utilisateurs et permissions
func SetupRoles() {
	orgName := os.Getenv("CASDOOR_ORGANIZATION_NAME")

	// Mettre à jour les rôles existants avec les utilisateurs
	roleUpdates := []struct {
		name  string
		users []string
	}{
		{
			name:  "student",
			users: casdoorNames(orgName, "1.student@test.com", "2.student@test.com", "3.student@test.com", "4.student@test.com"),
		},
		{
			name:  "supervisor",
			users: casdoorNames(orgName, "1.supervisor@test.com", "2.supervisor@test.com"),
		},
		{
			name:  "administrator",
			users: casdoorNames(orgName, "1.supervisor@test.com"),
		},
	}

	// Charger la politique avant de configurer les permissions
	errLoadPolicy := casdoor.Enforcer.LoadPolicy()
	if errLoadPolicy != nil {
		log.Printf("Attention: Échec du chargement de la politique")
	}

	// Mettre à jour chaque rôle avec ses utilisateurs
	for _, update := range roleUpdates {
		existingRole, err := casdoorsdk.GetRole(update.name)
		if err != nil {
			log.Printf("Erreur lors de la récupération du rôle %s: %v", update.name, err)
			continue
		}

		if existingRole != nil {
			existingRole.Users = update.users
			_, err := casdoorsdk.UpdateRole(existingRole)
			if err != nil {
				log.Printf("Erreur lors de la mise à jour du rôle %s: %v", update.name, err)
			} else {
				log.Printf("Rôle mis à jour: %s avec %d utilisateurs", update.name, len(update.users))
			}
		}
	}

	// Ajouter les permissions (politiques)
	casdoor.Enforcer.AddPolicy("student", "/api/v1/courses/*", "GET")
	casdoor.Enforcer.AddPolicy("administrator", "/api/v1/*", "(GET|PATCH|POST|DELETE)")

	log.Println("Permissions configurées pour les rôles")
}

// casdoorNames gives the "org/name" a Casdoor role lists for each email:
// sign-up names accounts itself (casdoor.NewUsername).
func casdoorNames(orgName string, emails ...string) []string {
	names := make([]string, 0, len(emails))
	for _, email := range emails {
		if user, err := casdoorsdk.GetUserByEmail(email); err == nil && user != nil {
			names = append(names, orgName+"/"+user.Name)
		}
	}
	return names
}

// seedPassword is what every local stack, the integration run and the front
// E2E sign in with on the seeded accounts. Sign-up refuses it (password rule),
// so it is set straight in Casdoor once the account exists (Casdoor wants 6+).
const seedPassword = "testtest"

func addSeedUser(userService services.UserService, input dto.CreateUserInput) (*dto.UserOutput, error) {
	user, err := userService.AddUser(input)
	if err != nil {
		return nil, err
	}
	if _, err := casdoorsdk.SetPassword(os.Getenv("CASDOOR_ORGANIZATION_NAME"), user.UserName, "", seedPassword); err != nil {
		return nil, err
	}
	return user, nil
}

func SetupUsers() {
	userService := services.NewUserService(
		services.NewCasdoorUserClient(),
		paymentServices.NewPaymentDeletionHelper(sqldb.DB),
	)
	tosTime := time.Now().UTC().Format(time.RFC3339)
	tosVersion := "2025-01-01"
	// Registration applies the password rule, so each account starts with a
	// password the rule accepts; addSeedUser then gives it the dev one.
	const fixturePassword = "Fixture-pass-1"

	_, err := addSeedUser(userService, dto.CreateUserInput{DisplayName: "1 Student", Email: "1.student@test.com", Password: fixturePassword, FirstName: "Student", LastName: "1", TosAcceptedAt: tosTime, TosVersion: tosVersion})
	if err != nil {
		log.Fatal(err.Error())
	}
	_, err = addSeedUser(userService, dto.CreateUserInput{DisplayName: "2 Student", Email: "2.student@test.com", Password: fixturePassword, FirstName: "Student", LastName: "2", TosAcceptedAt: tosTime, TosVersion: tosVersion})
	if err != nil {
		log.Fatal(err.Error())
	}
	_, err = addSeedUser(userService, dto.CreateUserInput{DisplayName: "3 Student", Email: "3.student@test.com", Password: fixturePassword, FirstName: "Student", LastName: "3", TosAcceptedAt: tosTime, TosVersion: tosVersion})
	if err != nil {
		log.Fatal(err.Error())
	}
	_, err = addSeedUser(userService, dto.CreateUserInput{DisplayName: "4 Student", Email: "4.student@test.com", Password: fixturePassword, FirstName: "Student", LastName: "4", TosAcceptedAt: tosTime, TosVersion: tosVersion})
	if err != nil {
		log.Fatal(err.Error())
	}

	supervisor, err := addSeedUser(userService, dto.CreateUserInput{DisplayName: "1 Supervisor", Email: "1.supervisor@test.com", Password: fixturePassword, FirstName: "Supervisor", LastName: "1", TosAcceptedAt: tosTime, TosVersion: tosVersion})
	if err != nil {
		log.Fatal(err.Error())
	}
	// A signup is a member only: the supervisors get their role as an administrator would give it.
	if _, err = casdoor.Enforcer.AddGroupingPolicy(supervisor.Id.String(), "administrator"); err != nil {
		log.Fatal(err.Error())
	}
	supervisor, err = addSeedUser(userService, dto.CreateUserInput{DisplayName: "2 Supervisor", Email: "2.supervisor@test.com", Password: fixturePassword, FirstName: "Supervisor", LastName: "2", TosAcceptedAt: tosTime, TosVersion: tosVersion})
	if err != nil {
		log.Fatal(err.Error())
	}
	// A signup is a member only: the supervisors get their role as an administrator would give it.
	if _, err = casdoor.Enforcer.AddGroupingPolicy(supervisor.Id.String(), "administrator"); err != nil {
		log.Fatal(err.Error())
	}
}

func DeleteAllObjects() {
	// SAFETY CHECK: Verify we're using the test database before deleting anything
	var dbName string
	sqldb.DB.Raw("SELECT current_database()").Scan(&dbName)
	if dbName != "ocf_test" && dbName != "" {
		panic(fmt.Sprintf("❌ DANGER: Attempted to delete data from NON-TEST database '%s'! Tests must use 'ocf_test' database. Check your .env.test file.", dbName))
	}
	fmt.Printf("✅ Safety check passed: Using test database '%s'\n", dbName)

	userService := services.NewUserService(
		services.NewCasdoorUserClient(),
		paymentServices.NewPaymentDeletionHelper(sqldb.DB),
	)

	casdoor.Enforcer.RemovePolicy("administrator")
	casdoor.Enforcer.RemovePolicy("member")
	casdoor.Enforcer.RemoveGroupingPolicy("*")

	users, _ := casdoorsdk.GetUsers()
	for _, user := range users {
		userService.DeleteUser(user.Id)
		casdoor.Enforcer.RemoveGroupingPolicy(user.Id)
	}

	roles, _ := casdoorsdk.GetRoles()
	for _, role := range roles {
		casdoorsdk.DeleteRole(role)
	}

	groups, _ := casdoorsdk.GetGroups()
	for _, group := range slices.Backward(groups) {
		_, err := casdoorsdk.DeleteGroup(group)
		if err != nil {
			fmt.Println(err.Error())
		}

	}

	models, _ := casdoorsdk.GetModels()
	for _, model := range models {
		casdoorsdk.DeleteModel(model)
	}

	gs := genericServices.NewGenericService(sqldb.DB, nil)

	coursesPages, _, _ := gs.GetEntities(courseModels.Course{}, 1, 100, map[string]any{}, nil)
	coursesDtoArray, _ := gs.GetDtoArrayFromEntitiesPages(coursesPages, courseModels.Course{}, "Course")

	for _, courseDto := range coursesDtoArray {
		id := gs.ExtractUuidFromReflectEntity(courseDto)
		courseDto := courseDto.(*coursesDto.CourseOutput)
		courseToDelete := &courseModels.Course{
			BaseModel: baseModels.BaseModel{
				ID: id,
			},
			Name: courseDto.Name,
		}

		_ = gs.DeleteEntityAsSystem(id, courseToDelete, true) // best-effort test cleanup
	}

}

func SetupFunctionnalTests(tb testing.TB) func(tb testing.TB) {
	log.Println("setup test")

	SetupTestDatabase()
	SetupCasdoor()

	DeleteAllObjects()

	coursesRegistration.RegisterSession(ems.GlobalEntityRegistrationService)
	coursesRegistration.RegisterPage(ems.GlobalEntityRegistrationService)
	coursesRegistration.RegisterSection(ems.GlobalEntityRegistrationService)
	coursesRegistration.RegisterChapter(ems.GlobalEntityRegistrationService)
	coursesRegistration.RegisterCourse(ems.GlobalEntityRegistrationService)
	authRegistration.RegisterSshKey(ems.GlobalEntityRegistrationService)

	SetupBasicRoles() // Créer les rôles de base d'abord
	SetupUsers()      // Les utilisateurs peuvent maintenant être créés avec des rôles existants
	SetupGroups()     // Puis les groupes
	SetupRoles()      // Enfin configurer les permissions et assigner les utilisateurs aux rôles

	return func(tb testing.TB) {
		log.Println("teardown test")
		//DeleteAllObjects()
	}
}
