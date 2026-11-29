// src/pages/sfw/SFWMailView.tsx
import React from 'react';
import { useParams } from '@tanstack/react-router';
import { useQuery } from '@tanstack/react-query';
import EmailReadingPane from '../../../components/sfw/EmailReadingPane';
import { getSceneView } from '../../../platform/velvet/catalogViewModels';
import { queryKeys } from '../../../platform/query/keys';
import { useFavorites } from '../../../hooks/useFavorites';
import { t } from '@lingui/core/macro';

interface MailViewScene {
  id: string;
  libraryId?: string;
  title: string;
  description?: string;
  createdAt: string;
  studio?: { id?: string; name: string };
  performers?: Array<{ id?: string; name: string }>;
  tags?: Array<{ id?: string; name: string }>;
  artworkUrl?: string;
  durationSeconds?: number;
}

const SFWMailView: React.FC = () => {
  const { id = '' } = useParams({ strict: false });
  const { isSceneFavorited, addSceneFavorite, removeSceneFavorite } = useFavorites();
  const { data, isLoading: loading } = useQuery({
    queryKey: queryKeys.scene({ id: id || '', view: 'sfw-mail' }),
    queryFn: ({ signal }) =>
      getSceneView(id, signal).then((scene) => ({
        findScene: {
          id: scene.id,
          libraryId: scene.libraryId,
          title: scene.title,
          description: scene.description,
          createdAt: scene.createdAt,
          studio: scene.studio,
          performers: scene.performers,
          tags: scene.tags,
          artworkUrl: scene.artworkUrl,
          durationSeconds: scene.durationSeconds,
        } satisfies MailViewScene,
      })),
    enabled: !!id,
  });

  if (loading) {
    return (
      <div className="flex items-center justify-center h-full text-gray-400 text-sm">
        {t`Loading...`}
      </div>
    );
  }

  const scene = data?.findScene;
  if (!scene) {
    return (
      <div className="flex items-center justify-center h-full text-gray-400 text-sm">
        {t`Message not found`}
      </div>
    );
  }

  const starred = isSceneFavorited(scene.id);
  const handleToggleStar = () => {
    if (starred) {
      void removeSceneFavorite(scene.id);
    } else {
      void addSceneFavorite({
        id: scene.id,
        libraryId: scene.libraryId,
        title: scene.title,
        studio: scene.studio ? { id: scene.studio.id || '', name: scene.studio.name } : undefined,
        performers: scene.performers?.flatMap((performer) =>
          performer.id ? [{ id: performer.id, name: performer.name }] : []
        ),
        tags: scene.tags?.flatMap((tag) => (tag.id ? [{ id: tag.id, name: tag.name }] : [])),
        paths: scene.artworkUrl ? { screenshot: scene.artworkUrl } : undefined,
        files:
          typeof scene.durationSeconds === 'number'
            ? [{ duration: scene.durationSeconds }]
            : undefined,
      });
    }
  };

  return <EmailReadingPane scene={scene} isStarred={starred} onToggleStar={handleToggleStar} />;
};

export default SFWMailView;
