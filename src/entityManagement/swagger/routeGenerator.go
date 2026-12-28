// src/entityManagement/swagger/routeGenerator.go
package swagger

import (
	"fmt"
	"log"
	"maps"
	"reflect"
	"slices"
	"strings"

	"soli/formations/src/auth/casdoor"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	controller "soli/formations/src/entityManagement/routes"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// SwaggerRouteGenerator génère des routes documentées basées sur les métadonnées
type SwaggerRouteGenerator struct {
	genericController controller.GenericController
	db                *gorm.DB
}

func NewSwaggerRouteGenerator(db *gorm.DB) *SwaggerRouteGenerator {
	return &SwaggerRouteGenerator{
		genericController: controller.NewGenericController(db, casdoor.Enforcer),
		db:                db,
	}
}

// planChainBuilder converts an action's declarative PlanRequirement into the
// concrete plan-gating middlewares. It is injected from main via
// SetPlanChainBuilder rather than imported, because the payment middleware that
// implements it would otherwise create a swagger→payment import cycle. A nil
// builder means "none installed" — a plan-gated action then fails fast at mount
// (see registerActionRoutes) instead of mounting unprotected.
var planChainBuilder func(entityManagementInterfaces.PlanRequirement) []gin.HandlerFunc

// SetPlanChainBuilder installs (or, with nil, resets) the builder that turns an
// action's PlanRequirement into plan-gating middlewares. Called once at startup
// from main before routes are mounted.
func SetPlanChainBuilder(builder func(entityManagementInterfaces.PlanRequirement) []gin.HandlerFunc) {
	planChainBuilder = builder
}

// RegisterDocumentedRoutes enregistre toutes les routes documentées. CRUD routes
// come from the entity's Access rules when it declares them, else they stay
// gated on its SwaggerConfig; custom actions are mounted for every entity that
// declares them, even without a SwaggerConfig.
func (srg *SwaggerRouteGenerator) RegisterDocumentedRoutes(router *gin.RouterGroup, authMiddleware gin.HandlerFunc, identifyMiddleware gin.HandlerFunc) {
	service := ems.GlobalEntityRegistrationService
	swaggerConfigs := service.GetAllSwaggerConfigs()
	allActions := service.GetAllActions()

	declaredAccess := service.GetAllDeclaredAccess()
	for entityName, declared := range declaredAccess {
		srg.registerDeclaredEntityRoutes(router, entityName, *declared, authMiddleware, identifyMiddleware)
	}
	for entityName, config := range swaggerConfigs {
		if declaredAccess[entityName] == nil {
			srg.registerEntityRoutes(router, entityName, config, authMiddleware, identifyMiddleware)
		}
	}

	for entityName, actions := range allActions {
		srg.registerActionRoutes(router, entityName, actions, authMiddleware)
	}
}

// registerActionRoutes mounts an entity's custom actions. Each action route runs
// the auth middleware, then any per-action middlewares, then the handler — all
// built from their factories with the generator's db handle.
func (srg *SwaggerRouteGenerator) registerActionRoutes(router *gin.RouterGroup, entityName string, actions []entityManagementInterfaces.ActionConfig, authMiddleware gin.HandlerFunc) {
	basePath := ems.ResourceBasePath(entityName)

	for _, action := range actions {
		handlers := make([]gin.HandlerFunc, 0, len(action.Middlewares)+2)
		handlers = append(handlers, authMiddleware)

		// The plan-gating chain runs BETWEEN the auth middleware and the action's
		// own middlewares/handler, so plan resolution sees the authenticated user
		// while still guarding the handler. A PlanRequirement with no builder
		// installed is a fail-closed startup bug: panic rather than mount the
		// route unprotected.
		if action.Plan != nil {
			if planChainBuilder == nil {
				panic(fmt.Sprintf("entity %q action %q declares a PlanRequirement but no plan-chain builder is set (call swagger.SetPlanChainBuilder at startup)", entityName, action.Name))
			}
			handlers = append(handlers, planChainBuilder(*action.Plan)...)
		}

		for _, factory := range action.Middlewares {
			handlers = append(handlers, factory(srg.db))
		}
		handlers = append(handlers, action.Handler(srg.db))

		fullPath := basePath + ems.ActionRelativePath(action)
		router.Handle(action.Method, fullPath, handlers...)
		log.Printf("  ⚡ %s %s (action %s on %s)", action.Method, fullPath, action.Name, entityName)
	}
}

// registerEntityRoutes crée les routes pour une entité spécifique
func (srg *SwaggerRouteGenerator) registerEntityRoutes(router *gin.RouterGroup, entityName string, config *entityManagementInterfaces.EntitySwaggerConfig, authMiddleware gin.HandlerFunc, identifyMiddleware gin.HandlerFunc) {
	// Déterminer le path de base (pluriel, en minuscules)
	basePath := ems.ResourceBasePath(entityName)
	entityGroup := router.Group(basePath)

	log.Printf("📚 Registering documented routes for %s at %s", entityName, basePath)

	// Route GET /entities (Get All)
	if config.GetAll != nil {
		handler := srg.createGetAllHandler(config.GetAll)
		if config.GetAll.Security {
			entityGroup.GET("", authMiddleware, handler)
		} else {
			// Public read, but still identify the caller when a token is present:
			// a VisibilityScope widens for administrators, and with no middleware
			// at all userRoles is never set so an admin looks anonymous (#444).
			entityGroup.GET("", identifyMiddleware, handler)
		}
		log.Printf("  ✅ GET %s (GetAll)", basePath)
	}

	// Route GET /entities/:id (Get One)
	if config.GetOne != nil {
		handler := srg.createGetOneHandler(config.GetOne)
		if config.GetOne.Security {
			entityGroup.GET("/:id", authMiddleware, handler)
		} else {
			entityGroup.GET("/:id", identifyMiddleware, handler)
		}
		log.Printf("  ✅ GET %s/:id (GetOne)", basePath)
	}

	// Route POST /entities (Create)
	if config.Create != nil {
		handler := srg.createCreateHandler(config.Create)
		if config.Create.Security {
			entityGroup.POST("", authMiddleware, handler)
		} else {
			entityGroup.POST("", handler)
		}
		log.Printf("  ✅ POST %s (Create)", basePath)
	}

	// Route PATCH /entities/:id (Update)
	if config.Update != nil {
		handler := srg.createUpdateHandler(config.Update)
		if config.Update.Security {
			entityGroup.PATCH("/:id", authMiddleware, handler)
		} else {
			entityGroup.PATCH("/:id", handler)
		}
		log.Printf("  ✅ PATCH %s/:id (Update)", basePath)
	}

	// Route DELETE /entities/:id (Delete)
	if config.Delete != nil {
		handler := srg.createDeleteHandler(config.Delete)
		if config.Delete.Security {
			entityGroup.DELETE("/:id", authMiddleware, handler)
		} else {
			entityGroup.DELETE("/:id", handler)
		}
		log.Printf("  ✅ DELETE %s/:id (Delete)", basePath)
	}
}

// Handlers avec documentation automatique

func (srg *SwaggerRouteGenerator) createGetAllHandler(operation *entityManagementInterfaces.SwaggerOperation) gin.HandlerFunc {
	return gin.HandlerFunc(func(ctx *gin.Context) {
		// Ajouter des métadonnées Swagger dans les headers pour la documentation
		ctx.Header("X-Swagger-Summary", operation.Summary)
		ctx.Header("X-Swagger-Description", operation.Description)
		ctx.Header("X-Swagger-Tags", strings.Join(operation.Tags, ","))

		// Déléguer au contrôleur générique
		srg.genericController.GetEntities(ctx)
	})
}

func (srg *SwaggerRouteGenerator) createGetOneHandler(operation *entityManagementInterfaces.SwaggerOperation) gin.HandlerFunc {
	return gin.HandlerFunc(func(ctx *gin.Context) {
		ctx.Header("X-Swagger-Summary", operation.Summary)
		ctx.Header("X-Swagger-Description", operation.Description)
		ctx.Header("X-Swagger-Tags", strings.Join(operation.Tags, ","))

		srg.genericController.GetEntity(ctx)
	})
}

func (srg *SwaggerRouteGenerator) createCreateHandler(operation *entityManagementInterfaces.SwaggerOperation) gin.HandlerFunc {
	return gin.HandlerFunc(func(ctx *gin.Context) {
		ctx.Header("X-Swagger-Summary", operation.Summary)
		ctx.Header("X-Swagger-Description", operation.Description)
		ctx.Header("X-Swagger-Tags", strings.Join(operation.Tags, ","))

		srg.genericController.AddEntity(ctx)
	})
}

func (srg *SwaggerRouteGenerator) createUpdateHandler(operation *entityManagementInterfaces.SwaggerOperation) gin.HandlerFunc {
	return gin.HandlerFunc(func(ctx *gin.Context) {
		ctx.Header("X-Swagger-Summary", operation.Summary)
		ctx.Header("X-Swagger-Description", operation.Description)
		ctx.Header("X-Swagger-Tags", strings.Join(operation.Tags, ","))

		srg.genericController.EditEntity(ctx)
	})
}

func (srg *SwaggerRouteGenerator) createDeleteHandler(operation *entityManagementInterfaces.SwaggerOperation) gin.HandlerFunc {
	return gin.HandlerFunc(func(ctx *gin.Context) {
		ctx.Header("X-Swagger-Summary", operation.Summary)
		ctx.Header("X-Swagger-Description", operation.Description)
		ctx.Header("X-Swagger-Tags", strings.Join(operation.Tags, ","))

		srg.genericController.DeleteEntity(ctx, true)
	})
}

// DocumentationGenerator génère la documentation Swagger au format OpenAPI
type DocumentationGenerator struct{}

func NewDocumentationGenerator() *DocumentationGenerator {
	return &DocumentationGenerator{}
}

// GenerateOpenAPISpec avec génération complète de schémas
func (dg *DocumentationGenerator) GenerateOpenAPISpec() map[string]any {
	swaggerConfigs := ems.GlobalEntityRegistrationService.GetAllSwaggerConfigs()

	spec := map[string]any{
		"openapi": "3.0.0",
		"info": map[string]any{
			"title":       "OCF API - Auto-generated",
			"version":     "1.0.0",
			"description": "API documentation automatically generated from entity metadata",
		},
		"paths": make(map[string]any),
		"components": map[string]any{
			"schemas": dg.generateSchemas(swaggerConfigs),
			"securitySchemes": map[string]any{
				"Bearer": map[string]any{
					"type":         "http",
					"scheme":       "bearer",
					"bearerFormat": "JWT",
					"description":  "JWT token for authentication",
				},
			},
		},
	}

	paths := spec["paths"].(map[string]any)

	for entityName, config := range swaggerConfigs {
		basePath := ems.ResourceBasePath(entityName)

		// GET /entities (Get All)
		if config.GetAll != nil {
			if paths[basePath] == nil {
				paths[basePath] = make(map[string]any)
			}
			paths[basePath].(map[string]any)["get"] = withDeclaredListParameters(withDeclaredInclude(withRuleRefusals(dg.generateGetAllOperationSpec(config.GetAll, entityName), entityName, "GET"), entityName), entityName)
		}

		// POST /entities (Create) avec requestBody
		if config.Create != nil {
			if paths[basePath] == nil {
				paths[basePath] = make(map[string]any)
			}
			paths[basePath].(map[string]any)["post"] = withRuleRefusals(dg.generateCreateOperationSpec(config.Create, entityName), entityName, "POST")
		}

		// GET /entities/{id} (Get One)
		pathWithId := basePath + "/{id}"
		if config.GetOne != nil {
			if paths[pathWithId] == nil {
				paths[pathWithId] = make(map[string]any)
			}
			paths[pathWithId].(map[string]any)["get"] = withDeclaredInclude(withRuleRefusals(dg.generateGetOneOperationSpec(config.GetOne, entityName), entityName, "GET"), entityName)
		}

		// PATCH /entities/{id} (Update) avec requestBody
		if config.Update != nil {
			if paths[pathWithId] == nil {
				paths[pathWithId] = make(map[string]any)
			}
			paths[pathWithId].(map[string]any)["patch"] = withRuleRefusals(dg.generateUpdateOperationSpec(config.Update, entityName), entityName, "PATCH")
		}

		// DELETE /entities/{id} (Delete)
		if config.Delete != nil {
			if paths[pathWithId] == nil {
				paths[pathWithId] = make(map[string]any)
			}
			paths[pathWithId].(map[string]any)["delete"] = withRuleRefusals(dg.generateDeleteOperationSpec(config.Delete, entityName), entityName, "DELETE")
		}
	}

	// Custom actions — emitted for every entity declaring them, independently of
	// whether the entity has a SwaggerConfig.
	for entityName, actions := range ems.GlobalEntityRegistrationService.GetAllActions() {
		basePath := ems.ResourceBasePath(entityName)
		tag := entityName
		if config := swaggerConfigs[entityName]; config != nil && config.Tag != "" {
			tag = config.Tag
		}
		for _, action := range actions {
			pathKey := basePath + "/" + action.Name
			if action.Scope == entityManagementInterfaces.ActionScopeItem {
				pathKey = basePath + "/{id}/" + action.Name
			}
			if paths[pathKey] == nil {
				paths[pathKey] = make(map[string]any)
			}
			paths[pathKey].(map[string]any)[strings.ToLower(action.Method)] = dg.generateActionOperationSpec(action, entityName, tag)
		}
	}

	return spec
}

// withRuleRefusals keeps, for an entity that declares Access, only the
// refusals its rule can give: 401 unless anonymous callers pass, and 403
// unless the operation is a read members may call: a read rule that narrows
// filters the list and answers 404 on GET /:id. A write keeps 403 even when
// every member passes its rule, since its business Before hook may refuse.
func withRuleRefusals(spec map[string]any, entityName, method string) map[string]any {
	declared := ems.GlobalEntityRegistrationService.GetDeclaredAccess(entityName)
	if declared == nil {
		return spec
	}
	rule := declared.RuleFor(method)
	responses := spec["responses"].(map[string]any)
	if rule.AdmitsAnonymous() {
		delete(responses, "401")
	}
	if method == "GET" && rule.AdmitsMembers() {
		delete(responses, "403")
	}
	return spec
}

// withDeclaredListParameters documents, for an entity that declares Access,
// the generic list's pagination and the entity's filters, by name.
func withDeclaredListParameters(spec map[string]any, entityName string) map[string]any {
	service := ems.GlobalEntityRegistrationService
	if service.GetDeclaredAccess(entityName) == nil {
		return spec
	}
	params, _ := spec["parameters"].([]map[string]any)
	params = append(params,
		queryParameter("page", "integer", "Page number (offset pagination, default: 1)"),
		queryParameter("size", "integer", fmt.Sprintf("Page size (offset pagination, default: %d, max: %d)", controller.DefaultPageSize, controller.MaxPageSize)),
		queryParameter("cursor", "string", "Cursor for cursor-based pagination (use empty string for first page)"),
		queryParameter("limit", "integer", fmt.Sprintf("Limit for cursor pagination (default: %d, max: %d)", controller.DefaultCursorLimit, controller.MaxCursorLimit)),
	)
	filters := service.GetFilters(entityName)
	for _, name := range slices.Sorted(maps.Keys(filters)) {
		params = append(params, queryParameter(name, "string", filters[name].Doc))
	}
	spec["parameters"] = params
	return spec
}

// withDeclaredInclude documents, for an entity that declares Access, the
// include parameter both generic reads take.
func withDeclaredInclude(spec map[string]any, entityName string) map[string]any {
	if ems.GlobalEntityRegistrationService.GetDeclaredAccess(entityName) == nil {
		return spec
	}
	params, _ := spec["parameters"].([]map[string]any)
	spec["parameters"] = append(params, queryParameter("include", "string",
		"Comma-separated list of relations to preload (case-insensitive, e.g., 'chapters' or 'Chapters', nested: 'chapters.sections')"))
	return spec
}

func queryParameter(name, schemaType, description string) map[string]any {
	return map[string]any{"name": name, "in": "query", "required": false, "description": description, "schema": map[string]any{"type": schemaType}}
}

// Générer les schémas à partir des DTOs enregistrés
func (dg *DocumentationGenerator) generateSchemas(configs map[string]*entityManagementInterfaces.EntitySwaggerConfig) map[string]any {
	schemas := make(map[string]any)

	for entityName := range configs {
		log.Printf("🧩 Generating schemas for entity: %s", entityName)

		// Retrieve DTOs from typed operations
		ops, _ := ems.GlobalEntityRegistrationService.GetEntityOps(entityName)
		var inputCreateDto, outputDto, inputEditDto any
		if ops != nil {
			inputCreateDto = ops.NewCreateDto()
			outputDto = ops.NewOutputDto()
			inputEditDto = ops.NewEditDto()
		}

		// Générer les schémas à partir des types Go
		if inputCreateDto != nil {
			schemaName := entityName + "CreateInput"
			schemas[schemaName] = dg.generateSchemaFromStruct(inputCreateDto)
			log.Printf("  📝 Generated schema: %s", schemaName)
		}

		if outputDto != nil {
			schemaName := entityName + "Output"
			schemas[schemaName] = dg.generateSchemaFromStruct(outputDto)
			log.Printf("  📝 Generated schema: %s", schemaName)
		}

		if inputEditDto != nil {
			schemaName := entityName + "UpdateInput"
			schemas[schemaName] = dg.generateSchemaFromStruct(inputEditDto)
			log.Printf("  📝 Generated schema: %s", schemaName)
		}
	}

	log.Printf("🧩 Total schemas generated: %d", len(schemas))
	return schemas
}

// Générer un schéma OpenAPI à partir d'une structure Go via réflexion
func (dg *DocumentationGenerator) generateSchemaFromStruct(structInstance any) map[string]any {
	// Utiliser la réflexion pour analyser la structure
	t := reflect.TypeOf(structInstance)
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	properties := make(map[string]any)
	required := []string{}

	for field := range t.Fields() {

		// Ignorer les champs non exportés
		if !field.IsExported() {
			continue
		}

		jsonTag := field.Tag.Get("json")
		bindingTag := field.Tag.Get("binding")

		// An untagged embedded struct is flattened by encoding/json, so its
		// fields belong to this schema (e.g. access.WithPermissions).
		if field.Anonymous && jsonTag == "" && field.Type.Kind() == reflect.Struct {
			embedded := dg.generateSchemaFromStruct(reflect.New(field.Type).Interface())
			maps.Copy(properties, embedded["properties"].(map[string]any))
			continue
		}

		// Ignorer les champs avec json:"-"
		if jsonTag == "-" {
			continue
		}

		fieldName := field.Name
		if jsonTag != "" {
			// Extraire le nom du tag json (avant la virgule)
			if parts := strings.Split(jsonTag, ","); len(parts) > 0 && parts[0] != "" {
				fieldName = parts[0]
			}
		}

		// Déterminer le type OpenAPI
		fieldType := dg.getOpenAPIType(field.Type)

		// Ajouter une description si disponible via le tag
		if description := field.Tag.Get("description"); description != "" {
			fieldType["description"] = description
		}

		properties[fieldName] = fieldType

		// Vérifier si le champ est requis via le tag binding
		if strings.Contains(bindingTag, "required") {
			required = append(required, fieldName)
		}
	}

	schema := map[string]any{
		"type":       "object",
		"properties": properties,
	}

	if len(required) > 0 {
		schema["required"] = required
	}

	return schema
}

// Convertir un type Go vers un type OpenAPI
func (dg *DocumentationGenerator) getOpenAPIType(t reflect.Type) map[string]any {
	switch t.Kind() {
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32:
		return map[string]any{"type": "integer", "format": "int32"}
	case reflect.Int64:
		return map[string]any{"type": "integer", "format": "int64"}
	case reflect.Float32:
		return map[string]any{"type": "number", "format": "float"}
	case reflect.Float64:
		return map[string]any{"type": "number", "format": "double"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Slice:
		elemType := dg.getOpenAPIType(t.Elem())
		return map[string]any{
			"type":  "array",
			"items": elemType,
		}
	case reflect.Pointer:
		// Pour les pointeurs, analyser le type sous-jacent
		return dg.getOpenAPIType(t.Elem())
	case reflect.Struct:
		// Pour les types comme time.Time, uuid.UUID, etc.
		switch t.String() {
		case "time.Time":
			return map[string]any{
				"type":   "string",
				"format": "date-time",
			}
		case "uuid.UUID":
			return map[string]any{
				"type":   "string",
				"format": "uuid",
			}
		default:
			return map[string]any{"type": "object"}
		}
	default:
		return map[string]any{"type": "string"}
	}
}

// Opérations spécialisées avec requestBody et réponses complètes

func (dg *DocumentationGenerator) generateCreateOperationSpec(operation *entityManagementInterfaces.SwaggerOperation, entityName string) map[string]any {
	spec := dg.generateBaseOperationSpec(operation)

	// Ajouter le requestBody pour POST
	spec["requestBody"] = map[string]any{
		"required": true,
		"content": map[string]any{
			"application/json": map[string]any{
				"schema": map[string]any{
					"$ref": fmt.Sprintf("#/components/schemas/%sCreateInput", entityName),
				},
			},
		},
	}

	// Ajouter les réponses détaillées
	spec["responses"] = map[string]any{
		"201": map[string]any{
			"description": fmt.Sprintf("%s created successfully", entityName),
			"content": map[string]any{
				"application/json": map[string]any{
					"schema": map[string]any{
						"$ref": fmt.Sprintf("#/components/schemas/%sOutput", entityName),
					},
				},
			},
		},
		"400": dg.generateErrorResponse("Bad request"),
		"401": dg.generateErrorResponse("Unauthorized"),
		"403": dg.generateErrorResponse("Forbidden"),
	}

	return spec
}

func (dg *DocumentationGenerator) generateUpdateOperationSpec(operation *entityManagementInterfaces.SwaggerOperation, entityName string) map[string]any {
	spec := dg.generateBaseOperationSpec(operation)

	// Ajouter le paramètre id
	spec["parameters"] = []map[string]any{
		{
			"name":        "id",
			"in":          "path",
			"required":    true,
			"description": fmt.Sprintf("%s ID", entityName),
			"schema": map[string]any{
				"type":   "string",
				"format": "uuid",
			},
		},
	}

	// Ajouter le requestBody pour PATCH
	spec["requestBody"] = map[string]any{
		"required": true,
		"content": map[string]any{
			"application/json": map[string]any{
				"schema": map[string]any{
					"$ref": fmt.Sprintf("#/components/schemas/%sUpdateInput", entityName),
				},
			},
		},
	}

	spec["responses"] = map[string]any{
		"204": map[string]any{
			"description": fmt.Sprintf("%s updated successfully", entityName),
		},
		"400": dg.generateErrorResponse("Bad request"),
		"401": dg.generateErrorResponse("Unauthorized"),
		"403": dg.generateErrorResponse("Forbidden"),
		"404": dg.generateErrorResponse("Not found"),
	}

	return spec
}

func (dg *DocumentationGenerator) generateGetAllOperationSpec(operation *entityManagementInterfaces.SwaggerOperation, entityName string) map[string]any {
	spec := dg.generateBaseOperationSpec(operation)

	if ems.GlobalEntityRegistrationService.IsArchivable(entityName) {
		spec["parameters"] = []map[string]any{
			{
				"name":        "include_archived",
				"in":          "query",
				"required":    false,
				"description": "Also return archived rows (hidden by default)",
				"schema":      map[string]any{"type": "boolean"},
			},
		}
	}

	spec["responses"] = map[string]any{
		"200": map[string]any{
			"description": fmt.Sprintf("List of %s", strings.ToLower(ems.Pluralize(entityName))),
			"content": map[string]any{
				"application/json": map[string]any{
					"schema": map[string]any{
						"type": "array",
						"items": map[string]any{
							"$ref": fmt.Sprintf("#/components/schemas/%sOutput", entityName),
						},
					},
				},
			},
		},
		"401": dg.generateErrorResponse("Unauthorized"),
		"403": dg.generateErrorResponse("Forbidden"),
	}

	return spec
}

func (dg *DocumentationGenerator) generateGetOneOperationSpec(operation *entityManagementInterfaces.SwaggerOperation, entityName string) map[string]any {
	spec := dg.generateBaseOperationSpec(operation)

	spec["parameters"] = []map[string]any{
		{
			"name":        "id",
			"in":          "path",
			"required":    true,
			"description": fmt.Sprintf("%s ID", entityName),
			"schema": map[string]any{
				"type":   "string",
				"format": "uuid",
			},
		},
	}

	spec["responses"] = map[string]any{
		"200": map[string]any{
			"description": fmt.Sprintf("%s details", entityName),
			"content": map[string]any{
				"application/json": map[string]any{
					"schema": map[string]any{
						"$ref": fmt.Sprintf("#/components/schemas/%sOutput", entityName),
					},
				},
			},
		},
		"401": dg.generateErrorResponse("Unauthorized"),
		"403": dg.generateErrorResponse("Forbidden"),
		"404": dg.generateErrorResponse("Not found"),
	}

	return spec
}

func (dg *DocumentationGenerator) generateDeleteOperationSpec(operation *entityManagementInterfaces.SwaggerOperation, entityName string) map[string]any {
	spec := dg.generateBaseOperationSpec(operation)

	spec["parameters"] = []map[string]any{
		{
			"name":        "id",
			"in":          "path",
			"required":    true,
			"description": fmt.Sprintf("%s ID", entityName),
			"schema": map[string]any{
				"type":   "string",
				"format": "uuid",
			},
		},
	}

	spec["responses"] = map[string]any{
		"204": map[string]any{
			"description": fmt.Sprintf("%s deleted successfully", entityName),
		},
		"401": dg.generateErrorResponse("Unauthorized"),
		"403": dg.generateErrorResponse("Forbidden"),
		"404": dg.generateErrorResponse("Not found"),
	}

	return spec
}

func (dg *DocumentationGenerator) generateBaseOperationSpec(operation *entityManagementInterfaces.SwaggerOperation) map[string]any {
	spec := map[string]any{
		"summary":     operation.Summary,
		"description": operation.Description,
		"tags":        operation.Tags,
	}

	if operation.Security {
		spec["security"] = []map[string]any{
			{"Bearer": []string{}},
		}
	}

	return spec
}

// generateActionOperationSpec builds the OpenAPI operation for a custom action.
// Summary/tags come from action.Swagger when provided, otherwise fall back to the
// action's Description and the entity tag. Item-scoped actions document the {id}
// path parameter; request/response schemas are reflected from RequestDTO /
// ResponseDTO when set.
func (dg *DocumentationGenerator) generateActionOperationSpec(action entityManagementInterfaces.ActionConfig, entityName, tag string) map[string]any {
	summary := action.Description
	tags := []string{tag}
	security := true
	if action.Swagger != nil {
		if action.Swagger.Summary != "" {
			summary = action.Swagger.Summary
		}
		if len(action.Swagger.Tags) > 0 {
			tags = action.Swagger.Tags
		}
		security = action.Swagger.Security
	}

	spec := map[string]any{
		"summary": summary,
		"tags":    tags,
	}
	if action.Description != "" {
		spec["description"] = action.Description
	}
	if security {
		spec["security"] = []map[string]any{{"Bearer": []string{}}}
	}

	if action.Scope == entityManagementInterfaces.ActionScopeItem {
		spec["parameters"] = []map[string]any{
			{
				"name":        "id",
				"in":          "path",
				"required":    true,
				"description": fmt.Sprintf("%s ID", entityName),
				"schema":      map[string]any{"type": "string", "format": "uuid"},
			},
		}
	}

	if action.RequestDTO != nil {
		spec["requestBody"] = map[string]any{
			"required": true,
			"content": map[string]any{
				"application/json": map[string]any{
					"schema": dg.generateSchemaFromStruct(action.RequestDTO),
				},
			},
		}
	}

	responses := map[string]any{
		"401": dg.generateErrorResponse("Unauthorized"),
		"403": dg.generateErrorResponse("Forbidden"),
	}
	if action.ResponseDTO != nil {
		responses["200"] = map[string]any{
			"description": "Success",
			"content": map[string]any{
				"application/json": map[string]any{
					"schema": dg.generateSchemaFromStruct(action.ResponseDTO),
				},
			},
		}
	} else {
		responses["200"] = map[string]any{"description": "Success"}
	}
	spec["responses"] = responses

	return spec
}

// Génération standardisée des réponses d'erreur
func (dg *DocumentationGenerator) generateErrorResponse(description string) map[string]any {
	return map[string]any{
		"description": description,
		"content": map[string]any{
			"application/json": map[string]any{
				"schema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"error_code": map[string]any{
							"type": "integer",
						},
						"error_message": map[string]any{
							"type": "string",
						},
					},
				},
			},
		},
	}
}
