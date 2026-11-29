import React from 'react';
import { useClientPolicy } from '../app/context/ClientPolicyProvider';

interface PolicyImageProps extends React.ImgHTMLAttributes<HTMLImageElement> {
  allowed?: boolean;
}

const PolicyImage = React.forwardRef<HTMLImageElement, PolicyImageProps>(
  ({ src, allowed, ...props }, ref) => {
    const { imagesAllowed } = useClientPolicy();
    return <img ref={ref} src={(allowed ?? imagesAllowed) ? src : undefined} {...props} />;
  }
);

PolicyImage.displayName = 'PolicyImage';

export default PolicyImage;
