// src/entityManagement/interfaces/swaggerInterface.go
package entityManagementInterfaces

// SwaggerOperation définit les métadonnées pour une opération CRUD
type SwaggerOperation struct {
	Summary     string   `json:"summary"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	Security    bool     `json:"security"` // Si l'opération nécessite une authentification
}

// EntitySwaggerConfig configure la documentation Swagger pour une entité
type EntitySwaggerConfig struct {
	Tag        string            `json:"tag"`         // Tag principal pour grouper les opérations
	EntityName string            `json:"entity_name"` // Nom de l'entité (au singulier)
	GetAll     *SwaggerOperation `json:"get_all,omitempty"`
	GetOne     *SwaggerOperation `json:"get_one,omitempty"`
	Create     *SwaggerOperation `json:"create,omitempty"`
	Update     *SwaggerOperation `json:"update,omitempty"`
	Delete     *SwaggerOperation `json:"delete,omitempty"`
}
