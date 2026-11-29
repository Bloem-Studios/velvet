import React from 'react';
import { t } from '@lingui/core/macro';

interface ErrorBoundaryState {
  hasError: boolean;
  error?: Error | null;
}

class ErrorBoundary extends React.Component<React.PropsWithChildren, ErrorBoundaryState> {
  constructor(props: React.PropsWithChildren) {
    super(props);
    this.state = { hasError: false, error: null };
  }

  static getDerivedStateFromError(error: Error): ErrorBoundaryState {
    return { hasError: true, error };
  }

  componentDidCatch(error: Error, errorInfo: React.ErrorInfo) {
    // Log for diagnostics

    console.error('Unhandled UI error:', error, errorInfo);
  }

  handleReload = () => {
    window.location.reload();
  };

  handleGoBack = () => {
    window.history.back();
  };

  render() {
    if (this.state.hasError) {
      return (
        <div className="min-h-screen bg-noir-950 text-pearl-50 flex items-center justify-center p-6">
          <div className="max-w-xl w-full bg-noir-900 border border-crimson-700 rounded-lg p-6 space-y-4">
            <h1 className="text-xl font-bold text-red-400">{t`We couldn't open this page`}</h1>
            <p className="text-pearl-300 text-sm">
              {t`Something unexpected happened. Reloading usually fixes it, or you can go back and try again.`}
            </p>
            <div className="flex gap-3">
              <button
                onClick={this.handleReload}
                className="bg-crimson-600 hover:bg-crimson-700 text-pearl-50 px-4 py-2 rounded text-sm"
              >
                {t`Reload page`}
              </button>
              <button
                onClick={this.handleGoBack}
                className="bg-noir-700 hover:bg-noir-600 text-pearl-50 px-4 py-2 rounded text-sm"
              >
                {t`Go back`}
              </button>
            </div>
          </div>
        </div>
      );
    }

    return this.props.children as React.ReactElement;
  }
}

export default ErrorBoundary;
