package handlers

import (
	"log"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/rajsinghtech/tsflow/backend/internal/services"
)

func (h *Handlers) GetDevices(c *gin.Context) {
	tn, ok := h.bindTailnet(c)
	if !ok {
		return
	}
	if tn.poller != nil {
		cachedDevices := tn.poller.GetDeviceCache().Devices()
		if len(cachedDevices) > 0 {
			c.JSON(http.StatusOK, gin.H{"devices": cachedDevices})
			return
		}
	}

	devices, err := tn.service.GetDevicesWithContext(c.Request.Context())
	if err != nil {
		if writeContextError(c, err) {
			return
		}
		log.Printf("ERROR GetDevices: %v", err)
		c.JSON(http.StatusOK, gin.H{"devices": []services.Device{}})
		return
	}

	c.JSON(http.StatusOK, devices)
}

func (h *Handlers) GetServicesAndRecords(c *gin.Context) {
	tn, ok := h.bindTailnet(c)
	if !ok {
		return
	}
	vipServices, staticRecords, err := tn.service.ServicesAndRecords(c.Request.Context())
	if err != nil {
		writeContextError(c, err)
		return
	}

	response := gin.H{
		"services": vipServices,
		"records":  staticRecords,
	}

	c.JSON(http.StatusOK, response)
}

func (h *Handlers) GetDNSNameservers(c *gin.Context) {
	tn, ok := h.bindTailnet(c)
	if !ok {
		return
	}
	nameservers, err := tn.service.GetDNSNameserversWithContext(c.Request.Context())
	if err != nil {
		if writeContextError(c, err) {
			return
		}
		log.Printf("ERROR GetDNSNameservers: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": err.Error(),
		})
		return
	}

	c.JSON(http.StatusOK, nameservers)
}
