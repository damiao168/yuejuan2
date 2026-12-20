package modelgovernance

import (
	"net/http"

	"edugrade-enterprise/services/api-gateway/internal/modelprovider"
)

func managedProviderKey(config ManagedAPIConfig) modelprovider.Key {
	return modelprovider.NewKey(config.ProviderKey, config.BaseURL, config.ModelName)
}

func doManagedGeneration(client *http.Client, req *http.Request, config ManagedAPIConfig) (*http.Response, error) {
	return modelprovider.GenerationCircuit.Do(client, req, managedProviderKey(config))
}
