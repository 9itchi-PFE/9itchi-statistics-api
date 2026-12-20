package handlers

import (
	"net/http"

	"9itchi-statistics-api/models"
	"9itchi-statistics-api/services"

	"github.com/gin-gonic/gin"
)

// Sources: GET /admin/statistics/sources (admin) daily counters split by source.
func Sources(svc services.AttributionService) gin.HandlerFunc {
	return func(c *gin.Context) {
		result, apiErr := svc.Sources(c.Request.Context(), dateRange(c))
		if apiErr != nil {
			models.FormatError(c, apiErr)
			return
		}
		c.JSON(http.StatusOK, result)
	}
}

// Funnel: GET /admin/statistics/funnel (admin) registered -> first CV -> first application -> payment per source.
func Funnel(svc services.AttributionService) gin.HandlerFunc {
	return func(c *gin.Context) {
		result, apiErr := svc.Funnel(c.Request.Context(), dateRange(c))
		if apiErr != nil {
			models.FormatError(c, apiErr)
			return
		}
		c.JSON(http.StatusOK, result)
	}
}

// ActiveSubscriptions: GET /admin/statistics/active-subscriptions (admin) paid subscriptions in force per day.
func ActiveSubscriptions(svc services.AttributionService) gin.HandlerFunc {
	return func(c *gin.Context) {
		result, apiErr := svc.ActiveSubscriptions(c.Request.Context(), dateRange(c))
		if apiErr != nil {
			models.FormatError(c, apiErr)
			return
		}
		c.JSON(http.StatusOK, result)
	}
}

// EraseUser: DELETE /internal/users/:id (internal) cut the link between a deleted account and its numbers.
func EraseUser(svc services.AttributionService) gin.HandlerFunc {
	return func(c *gin.Context) {
		if apiErr := svc.Erase(c.Request.Context(), c.Param("id")); apiErr != nil {
			models.FormatError(c, apiErr)
			return
		}
		c.Status(http.StatusNoContent)
	}
}
