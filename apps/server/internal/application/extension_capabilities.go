package application

import (
	"fmt"

	"github.com/Velvet-Project/velvet-server/internal/extensionevidence"
	"github.com/Velvet-Project/velvet-server/internal/extensionjobs"
	"github.com/Velvet-Project/velvet-server/internal/extensionrelationships"
	"github.com/Velvet-Project/velvet-server/internal/extensions"
	"github.com/Velvet-Project/velvet-server/internal/extensionvector"
	"github.com/Velvet-Project/velvet-server/internal/faceinference"
)

// extensionCapabilityBrokers are the broker components this host offers to
// extensions. Optional components left nil are neither registered nor
// advertised.
type extensionCapabilityBrokers struct {
	jobs          *extensionjobs.Broker
	relationships *extensionrelationships.Broker
	evidence      *extensionevidence.Broker
	vector        *extensionvector.Broker
	face          *faceinference.Service
	faceModels    *faceinference.ModelDataEraser
}

// newExtensionCapabilityMux registers every offered capability once. The
// registry advertises exactly the capabilities registered here.
func newExtensionCapabilityMux(brokers extensionCapabilityBrokers) (*extensions.CapabilityMux, error) {
	mux := extensions.NewCapabilityMux()
	type registration struct {
		capability extensions.BrokerCapability
		operations []extensions.BrokerOperation
	}
	registrations := []registration{
		{extensions.BrokerJobSubmit, brokers.jobs.Operations()},
		{extensions.BrokerRelationshipProposalWrite, brokers.relationships.Operations()},
		{extensions.BrokerMetadataEvidenceRead, brokers.evidence.Operations()},
	}
	if brokers.vector != nil {
		registrations = append(registrations, registration{extensions.BrokerVectorStoreOwn, brokers.vector.Operations()})
	}
	if brokers.face != nil {
		registrations = append(registrations,
			registration{extensions.BrokerMediaSampleRead, brokers.face.MediaSampleOperations()},
			registration{extensions.BrokerFaceInferenceRun, brokers.face.FaceInferenceOperations()})
	}
	for _, item := range registrations {
		if err := mux.Register(item.capability, item.operations...); err != nil {
			return nil, fmt.Errorf("register extension %s capability: %w", item.capability, err)
		}
	}
	if brokers.vector != nil {
		if err := mux.RegisterDataOwner(brokers.vector); err != nil {
			return nil, fmt.Errorf("register extension vector data: %w", err)
		}
	}
	if brokers.faceModels != nil {
		if err := mux.RegisterDataOwner(brokers.faceModels); err != nil {
			return nil, fmt.Errorf("register face model lifecycle: %w", err)
		}
	}
	return mux, nil
}
