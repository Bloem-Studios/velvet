package httpapi

// HeldSceneCoversFixForTest exposes the provider view's fix for a plugin
// state to the black-box tests.
func HeldSceneCoversFixForTest(providerName, pluginID, state string, held int64) (string, string) {
	fix := heldSceneCoversFix(providerName, pluginID, state, held)
	if fix == nil {
		return "", ""
	}
	return fix.Code, fix.Message
}
