import { useContext } from 'react';
import { FavoritesContext } from '../app/context/FavoritesContext';

export function useFavorites() {
  return useContext(FavoritesContext);
}
