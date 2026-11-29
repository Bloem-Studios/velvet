import React from 'react';
import { useClientPolicy } from '../app/context/ClientPolicyProvider';

interface SmartImageProps extends React.ImgHTMLAttributes<HTMLImageElement> {
  placeholderSrc?: string;
}

// A resilient image that retries common cache/timestamp failures and then falls back
const SmartImage: React.FC<SmartImageProps> = ({
  src,
  alt,
  className,
  placeholderSrc = '/placeholder.svg',
  loading = 'lazy',
  decoding = 'async',
  referrerPolicy = 'no-referrer',
  ...rest
}) => {
  const { imagesAllowed } = useClientPolicy();
  const [currentSrc, setCurrentSrc] = React.useState<string | undefined>(
    imagesAllowed && typeof src === 'string' ? src : undefined
  );
  const [attempt, setAttempt] = React.useState<number>(0);

  React.useEffect(() => {
    // Reset when src changes
    setCurrentSrc(imagesAllowed && typeof src === 'string' ? src : undefined);
    setAttempt(0);
  }, [imagesAllowed, src]);

  const handleError = (e: React.SyntheticEvent<HTMLImageElement, Event>) => {
    const img = e.currentTarget;
    const url = currentSrc || '';

    if (attempt === 0 && url.includes('?t=')) {
      // Retry once without timestamp
      const noTs = url.split('?')[0];
      setAttempt(1);
      setCurrentSrc(noTs);
      return;
    }

    if (attempt === 1) {
      // Retry once with cache-bust
      const bust = `bust=${Date.now()}`;
      const hasQuery = (currentSrc || '').includes('?');
      const busted = `${currentSrc}${hasQuery ? '&' : '?'}${bust}`;
      setAttempt(2);
      setCurrentSrc(busted);
      return;
    }

    // Fallback
    if (img.src !== window.location.origin + placeholderSrc) {
      setAttempt(3);
      setCurrentSrc(placeholderSrc);
    }
  };

  return (
    <img
      src={currentSrc}
      alt={alt}
      className={className}
      loading={loading}
      decoding={decoding as any}
      referrerPolicy={referrerPolicy as any}
      onError={handleError}
      // Add low priority by default; callers can override with fetchPriority
      fetchPriority={(rest as any).fetchPriority || 'low'}
      {...rest}
    />
  );
};

export default SmartImage;
