import { t } from '@lingui/core/macro';
import type { useRecommendationFeedback } from './useRecommendationFeedback';
export default function RecommendationFeedbackStatus({
  feedback,
}: {
  feedback: ReturnType<typeof useRecommendationFeedback>;
}) {
  if (!feedback.enabled) return null;
  const download = () => {
    const url = URL.createObjectURL(
      new Blob([JSON.stringify({ recommendationFeedback: feedback.items }, null, 2)], {
        type: 'application/json',
      })
    );
    const a = document.createElement('a');
    a.href = url;
    a.download = 'velvet-recommendation-feedback.json';
    a.click();
    URL.revokeObjectURL(url);
  };
  return (
    <div className="mb-4 flex flex-wrap items-center gap-x-4 gap-y-1 text-sm text-pearl-400">
      {feedback.error && (
        <p role="alert">{t`Recommendation choices could not be loaded or saved. Check the user-data plugin and try again.`}</p>
      )}
      {feedback.undo && (
        <p role="status">
          {t`Recommendation choice saved.`}{' '}
          <button
            type="button"
            className="min-h-[44px] px-2 text-pearl-100 underline underline-offset-4 focus-visible:ring-2 focus-visible:ring-crimson-400"
            onClick={() => void feedback.undo?.()}
          >{t`Undo`}</button>
        </p>
      )}
      {feedback.items.length > 0 && (
        <>
          <button
            type="button"
            className="min-h-[44px] underline underline-offset-4 focus-visible:ring-2 focus-visible:ring-crimson-400"
            onClick={() => void feedback.update({ action: 'reset' })}
          >{t`Reset recommendation choices`}</button>
          <button
            type="button"
            className="min-h-[44px] underline underline-offset-4 focus-visible:ring-2 focus-visible:ring-crimson-400"
            onClick={download}
          >{t`Export recommendation choices`}</button>
        </>
      )}
    </div>
  );
}
