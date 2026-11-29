import React from 'react';

interface SearchStateCardProps {
  title: string;
  description: string;
  action?: React.ReactNode;
}

const SearchStateCard: React.FC<SearchStateCardProps> = ({ title, description, action }) => {
  return (
    <div className="card-noir px-6 py-12 text-center">
      <div className="mb-2 text-lg font-medium text-pearl-100">{title}</div>
      <p className="text-sm text-pearl-500">{description}</p>
      {action ? <div className="mt-4">{action}</div> : null}
    </div>
  );
};

export default SearchStateCard;
