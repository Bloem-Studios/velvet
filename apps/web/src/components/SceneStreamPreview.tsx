import React from 'react';
import { useQuery } from '@tanstack/react-query';
import { useClientPolicy } from '../app/context/ClientPolicyProvider';
import { canonicalSceneQueryOptions } from '../platform/velvet/canonicalSceneQueries';
import { canonicalPlaybackOptions } from '../platform/velvet/canonicalPlaybackSelection';
import { isClientPolicyFresh } from '../platform/policy/clientPolicy';
import { useCanonicalPlaybackSource } from '../hooks/useCanonicalPlaybackSource';
import ScenePreviewVideo from './ScenePreviewVideo';

/** A source-timeline continuation cannot use the generated preview: that file is a sampled montage. */
export default function SceneStreamPreview({
  sceneId,
  timelineUrl,
  positionMs,
  display = 'flat',
  onFailure,
}: {
  sceneId: string;
  timelineUrl: string;
  positionMs: number;
  /** A stereo display (a VR device) plays the stream whole: no flat-eye crop. */
  display?: 'flat' | 'stereo';
  onFailure: () => void;
}) {
  const { policy, imagesAllowed } = useClientPolicy();
  const allowed =
    imagesAllowed &&
    (policy
      ? isClientPolicyFresh(policy) && policy.rules.allowedRenditionClasses.includes('stream')
      : import.meta.env.MODE === 'test');
  const scene = useQuery({
    ...canonicalSceneQueryOptions(sceneId),
    enabled: allowed,
    staleTime: 30_000,
  });
  const selected = canonicalPlaybackOptions(scene.data).find(({ rendition }) =>
    rendition.seekAssets.some(
      (asset) => asset.type === 'vtt' && asset.status === 'ready' && asset.url === timelineUrl
    )
  );
  const { plan } = useCanonicalPlaybackSource({
    sceneId,
    editionId: selected?.edition.id,
    presentationId: selected?.presentation.id,
    renditionId: selected?.rendition.id,
    enabled: allowed && Boolean(selected),
    consumer: 'preview',
  });
  if (!allowed || !plan) return null;
  return (
    <ScenePreviewVideo
      url={plan.masterManifestUrl}
      hls
      initialPosition={positionMs / 1000}
      presentation={display === 'stereo' ? undefined : plan.presentation}
      onFailure={onFailure}
    />
  );
}
