// Runs before the shared test setup and before any test imports react-dom.
import { installReactCommitHook } from './reactCommitCounter';

installReactCommitHook();
