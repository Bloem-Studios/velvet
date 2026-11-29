import React, { useState, useEffect, useRef, useCallback } from 'react';
import { useNavigate } from '@tanstack/react-router';
import { configService } from '../../../config/runtime';
import { setJellyfinSession } from '../jellyfinSession';

import { t } from '@lingui/core/macro';

const AUTH_DISABLED = configService.getConfigSync().VITE_DISABLE_AUTH === 'true';
const APP_NAME = configService.getConfigSync().VITE_APP_NAME;

const getDeviceName = () => {
  const ua = navigator.userAgent;
  if (ua.includes('iPhone')) return 'iPhone';
  if (ua.includes('iPad')) return 'iPad';
  if (ua.includes('Android')) {
    if (ua.includes('TV') || ua.includes('AFT')) return 'Android TV';
    return 'Android';
  }
  if (ua.includes('Apple TV') || ua.includes('tvOS')) return 'Apple TV';
  if (ua.includes('Roku')) return 'Roku';
  if (ua.includes('Tizen')) return 'Samsung TV';
  if (ua.includes('WebOS')) return 'LG TV';
  return 'Device';
};

/**
 * Jellyfin Login Page - TV/Mobile Optimized
 *
 * This page is shown when the Jellyfin mobile/TV app tries to access our server.
 * Features:
 * - Large touch targets for mobile/remote control
 * - Focus states for TV navigation
 * - Auto-generate token when auth is disabled
 * - Option to browse content after login
 */
const JellyfinLogin: React.FC = () => {
  const navigate = useNavigate();
  const [token, setToken] = useState('');
  const [username, setUsername] = useState('');
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(false);
  const [success, setSuccess] = useState(false);
  const [generatedToken, setGeneratedToken] = useState('');
  const [autoGenerating, setAutoGenerating] = useState(AUTH_DISABLED);
  const [copied, setCopied] = useState(false);
  const tokenInputRef = useRef<HTMLInputElement>(null);

  const authenticateWithToken = useCallback(
    async (tokenToUse: string) => {
      const authResponse = await fetch('/jellyfin/Users/AuthenticateByName', {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          'X-Emby-Authorization': `MediaBrowser Client="WebView", Device="${getDeviceName()}", DeviceId="jellyfin-webview", Version="1.0"`,
        },
        // A pasted `username:code` works without the username field.
        body: JSON.stringify({ Username: username.trim() || 'User', Pw: tokenToUse.trim() }),
      });

      if (!authResponse.ok) {
        const authData = await authResponse.json().catch(() => ({}));
        throw new Error(authData.message || 'Invalid token');
      }

      const authData = await authResponse.json();
      // The access token is the device credential: keep it for this session only.
      setJellyfinSession({ accessToken: authData.AccessToken, userId: authData.User.Id });
      setSuccess(true);
    },
    [username]
  );

  // Auto-generate token when auth is disabled
  useEffect(() => {
    if (!(AUTH_DISABLED && autoGenerating)) return;
    let isStale = false;

    const autoGenerate = async () => {
      setLoading(true);
      try {
        // With authentication disabled the Jellyfin adapter accepts any credential as the
        // development user, so nothing is minted (media player credentials live in Velvet
        // Server and need a signed-in account).
        const credential = 'development:local-device';
        setGeneratedToken(credential);
        setToken(credential);
        await authenticateWithToken(credential);
      } catch (err) {
        if (isStale) return;
        setError(err instanceof Error ? err.message : 'Failed to generate token');
        setAutoGenerating(false);
      } finally {
        if (!isStale) setLoading(false);
      }
    };

    autoGenerate();
    return () => {
      isStale = true;
    };
  }, [authenticateWithToken, autoGenerating]);

  // Focus token input when not auto-generating
  useEffect(() => {
    if (!autoGenerating && tokenInputRef.current) {
      tokenInputRef.current.focus();
    }
  }, [autoGenerating]);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError('');
    setLoading(true);

    try {
      await authenticateWithToken(token);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Authentication failed');
    } finally {
      setLoading(false);
    }
  };

  const copyToken = async () => {
    try {
      await navigator.clipboard.writeText(generatedToken);
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    } catch {
      // Fallback for older browsers
      const textArea = document.createElement('textarea');
      textArea.value = generatedToken;
      document.body.appendChild(textArea);
      textArea.select();
      document.execCommand('copy');
      document.body.removeChild(textArea);
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    }
  };

  const goToBrowse = () => {
    navigate({ to: '/scenes' });
  };

  // Success screen - TV optimized with large buttons
  if (success) {
    return (
      <div className="min-h-screen bg-noir-950 flex items-center justify-center p-6 md:p-12">
        <div className="w-full max-w-2xl text-center">
          {/* Success Icon */}
          <div className="w-24 h-24 md:w-32 md:h-32 mx-auto mb-8 rounded-full bg-green-500/20 flex items-center justify-center">
            <svg
              className="w-12 h-12 md:w-16 md:h-16 text-green-400"
              fill="none"
              viewBox="0 0 24 24"
              stroke="currentColor"
            >
              <path
                strokeLinecap="round"
                strokeLinejoin="round"
                strokeWidth={3}
                d="M5 13l4 4L19 7"
              />
            </svg>
          </div>

          <h1 className="text-3xl md:text-5xl font-bold text-white mb-4">{t`Ready to Stream!`}</h1>
          <p className="text-xl md:text-2xl text-pearl-400 mb-8">
            {t`Your device is now connected to`} {APP_NAME}
          </p>

          {/* Token display for manual entry */}
          {generatedToken && (
            <div className="bg-noir-900 rounded-lg p-6 mb-8 border border-noir-700">
              <p className="text-pearl-400 mb-3">{t`Your device token:`}</p>
              <div className="flex items-center justify-center gap-4 flex-wrap">
                <code className="text-purple-400 text-sm md:text-base break-all bg-noir-800 px-4 py-2 rounded-lg">
                  {generatedToken}
                </code>
                <button
                  onClick={copyToken}
                  className="px-6 py-3 bg-purple-600 hover:bg-purple-500 focus:bg-purple-500 focus:ring-4 focus:ring-purple-500/50 text-white font-semibold rounded-lg transition-all text-lg"
                  autoFocus
                >
                  {copied ? 'Copied!' : 'Copy Token'}
                </button>
              </div>
            </div>
          )}

          {/* Action buttons - TV sized */}
          <div className="space-y-4">
            <button
              onClick={goToBrowse}
              className="w-full py-5 md:py-6 px-8 bg-purple-600 hover:bg-purple-500 focus:bg-purple-500 focus:ring-4 focus:ring-purple-500/50 text-white font-bold rounded-lg transition-all text-xl md:text-2xl"
            >
              {t`Browse Media`}
            </button>

            <div className="text-pearl-500 text-lg">
              <p>{t`Or use the Jellyfin app with:`}</p>
              <p className="text-white mt-2">
                {t`Username:`} <span className="text-purple-400">{t`User`}</span>
              </p>
              <p className="text-white">
                {t`Password:`} <span className="text-purple-400">{t`Your device token`}</span>
              </p>
            </div>
          </div>
        </div>
      </div>
    );
  }

  // Loading screen
  if (autoGenerating && loading) {
    return (
      <div className="min-h-screen bg-noir-950 flex items-center justify-center p-6">
        <div className="text-center">
          <div className="w-20 h-20 mx-auto mb-8">
            <svg
              className="animate-spin w-full h-full text-purple-500"
              fill="none"
              viewBox="0 0 24 24"
            >
              <circle
                className="opacity-25"
                cx="12"
                cy="12"
                r="10"
                stroke="currentColor"
                strokeWidth="4"
              />

              <path
                className="opacity-75"
                fill="currentColor"
                d="M4 12a8 8 0 018-8V0C5.373 0 0 5.373 0 12h4zm2 5.291A7.962 7.962 0 014 12H0c0 3.042 1.135 5.824 3 7.938l3-2.647z"
              />
            </svg>
          </div>
          <h1 className="text-3xl md:text-4xl font-bold text-white mb-4">{t`Connecting...`}</h1>
          <p className="text-xl text-pearl-400">{t`Setting up your device`}</p>
        </div>
      </div>
    );
  }

  // Login form - TV optimized
  return (
    <div className="min-h-screen bg-noir-950 flex items-center justify-center p-6 md:p-12">
      <div className="w-full max-w-xl">
        {/* Header */}
        <div className="text-center mb-12">
          <div className="w-20 h-20 mx-auto mb-6 rounded-lg bg-purple-600 flex items-center justify-center">
            <svg
              className="w-10 h-10 text-white"
              fill="none"
              viewBox="0 0 24 24"
              stroke="currentColor"
            >
              <path
                strokeLinecap="round"
                strokeLinejoin="round"
                strokeWidth={2}
                d="M14.752 11.168l-3.197-2.132A1 1 0 0010 9.87v4.263a1 1 0 001.555.832l3.197-2.132a1 1 0 000-1.664z"
              />

              <path
                strokeLinecap="round"
                strokeLinejoin="round"
                strokeWidth={2}
                d="M21 12a9 9 0 11-18 0 9 9 0 0118 0z"
              />
            </svg>
          </div>
          <h1 className="text-3xl md:text-5xl font-bold text-white mb-3">{APP_NAME}</h1>
          <p className="text-xl text-pearl-400">{t`Enter your device token to continue`}</p>
        </div>

        {/* Login Form */}
        <form onSubmit={handleSubmit} className="space-y-6">
          {/* Username - Optional, collapsed by default on TV */}
          <div className="hidden md:block">
            <label className="block text-lg text-pearl-400 mb-2">{t`Username (optional)`}</label>
            <input
              type="text"
              value={username}
              onChange={(e) => setUsername(e.target.value)}
              className="w-full px-6 py-4 bg-noir-900 border-2 border-noir-700 rounded-lg text-white text-xl placeholder-pearl-500 focus:outline-none focus:border-purple-500 focus:ring-4 focus:ring-purple-500/30 transition-all"
              placeholder={t`User`}
            />
          </div>

          {/* Token Input - Primary focus */}
          <div>
            <label className="block text-lg text-pearl-400 mb-2">{t`Device Token`}</label>
            <input
              ref={tokenInputRef}
              type="text"
              value={token}
              onChange={(e) => setToken(e.target.value)}
              className="w-full px-6 py-5 md:py-6 bg-noir-900 border-2 border-noir-700 rounded-lg text-white text-xl md:text-2xl placeholder-pearl-500 focus:outline-none focus:border-purple-500 focus:ring-4 focus:ring-purple-500/30 transition-all"
              placeholder={t`Paste token here`}
              autoComplete="off"
              autoCapitalize="off"
              spellCheck={false}
            />
          </div>

          {/* Error Message */}
          {error && (
            <div
              role="alert"
              className="bg-crimson-500/20 border-2 border-crimson-500/50 rounded-lg p-4 text-crimson-400 text-lg text-center"
            >
              {error}
            </div>
          )}

          {/* Submit Button - Large for TV remote */}
          <button
            type="submit"
            disabled={loading || !token}
            className="w-full py-5 md:py-6 px-8 bg-purple-600 hover:bg-purple-500 focus:bg-purple-500 disabled:bg-noir-700 disabled:text-pearl-500 text-white font-bold rounded-lg transition-all text-xl md:text-2xl focus:ring-4 focus:ring-purple-500/50 focus:outline-none"
          >
            {loading ? 'Connecting...' : 'Connect'}
          </button>
        </form>

        {/* Help Section */}
        <div className="mt-12 text-center">
          <p className="text-pearl-500 text-lg mb-4">{t`Need a token?`}</p>
          <div className="bg-noir-900 rounded-lg p-6 text-start">
            <ol className="text-pearl-400 text-lg space-y-3">
              <li className="flex items-start gap-3">
                <span className="flex-shrink-0 w-8 h-8 rounded-full bg-purple-600 text-white flex items-center justify-center font-bold">
                  {t`1`}
                </span>
                <span>{t`Open the web app on your computer`}</span>
              </li>
              <li className="flex items-start gap-3">
                <span className="flex-shrink-0 w-8 h-8 rounded-full bg-purple-600 text-white flex items-center justify-center font-bold">
                  {t`2`}
                </span>
                <span>{t`Go to Settings → Device Tokens`}</span>
              </li>
              <li className="flex items-start gap-3">
                <span className="flex-shrink-0 w-8 h-8 rounded-full bg-purple-600 text-white flex items-center justify-center font-bold">
                  {t`3`}
                </span>
                <span>{t`Generate a new token and enter it here`}</span>
              </li>
            </ol>
          </div>
        </div>
      </div>
    </div>
  );
};

export default JellyfinLogin;
