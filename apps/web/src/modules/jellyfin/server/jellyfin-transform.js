/**
 * Jellyfin/Emby Data Transformation Layer
 *
 * Transforms Stash GraphQL data into Jellyfin/Emby compatible formats.
 * Both Jellyfin and Emby share the same data format (common origin).
 */

import crypto from 'crypto';

// Jellyfin uses 100-nanosecond intervals ("ticks")
export const TICKS_PER_SECOND = 10000000;

// Generate a stable server ID (based on environment or random if not set)
let SERVER_ID = null;
export function getServerId() {
  if (!SERVER_ID) {
    // Use a hash of the app name or generate a stable UUID
    const seed = process.env.JELLYFIN_SERVER_ID || process.env.VITE_CUSTOM_APP_NAME || 'velvet';
    SERVER_ID = crypto.createHash('md5').update(seed).digest('hex');
  }
  return SERVER_ID;
}

/**
 * Get server info for Jellyfin/Emby clients
 * Matches format from Stash-Jellyfin-Proxy for maximum compatibility
 */
export function getServerInfo() {
  const serverName =
    process.env.JELLYFIN_SERVER_NAME || process.env.VITE_CUSTOM_APP_NAME || 'Stash Media Server';

  return {
    LocalAddress: process.env.PUBLIC_URL || process.env.LOCAL_ADDRESS || 'http://localhost:3000',
    ServerName: serverName,
    // Must report as "Jellyfin Server" for clients to use correct API paths
    ProductName: 'Jellyfin Server',
    // Use a real Jellyfin version for compatibility (must be 10.9+ for Streamyfin)
    Version: '10.10.3',
    Id: getServerId(),
    OperatingSystem: 'Linux',
    StartupWizardCompleted: true,
    // Capabilities
    SupportsLibraryMonitor: false,
    WebSocketPortNumber: 3000,
    CompletedInstallations: [],
    CanSelfRestart: false,
    CanLaunchWebBrowser: false,
    HasUpdateAvailable: false,
    HasPendingRestart: false,
    IsShuttingDown: false,
  };
}

/**
 * Convert seconds to Jellyfin ticks
 */
export function secondsToTicks(seconds) {
  return Math.floor((seconds || 0) * TICKS_PER_SECOND);
}

/**
 * Convert Jellyfin ticks to seconds
 */
export function ticksToSeconds(ticks) {
  return Math.floor((ticks || 0) / TICKS_PER_SECOND);
}

/**
 * Transform Stash scene to Jellyfin/Emby item
 * @param {object} scene - Stash scene object
 * @param {object} options - Optional parameters
 * @param {object} options.playbackProgress - Playback progress { positionSeconds, durationSeconds, completed }
 * @param {boolean} options.isFavorite - Whether the scene is in user's favorites
 * @param {boolean} options.downloadsEnabled - Whether downloads are enabled for this server
 * @returns {object} Jellyfin-compatible item
 */
export function stashSceneToJellyfinItem(scene, options = {}) {
  const { playbackProgress = null, isFavorite = false, downloadsEnabled = false } = options;
  const duration = scene.files?.[0]?.duration || 0;
  const durationTicks = secondsToTicks(duration);
  const positionTicks = playbackProgress ? secondsToTicks(playbackProgress.positionSeconds) : 0;

  // Build image tags - Stash always generates screenshots for scenes
  // so we always include Primary and Backdrop
  const imageTags = {
    Primary: scene.id,
    Backdrop: scene.id,
  };
  // Add Logo tag if scene has a studio with an image
  if (scene.studio?.image_path) {
    imageTags.Logo = scene.id;
  }

  // Build media sources
  const mediaSources = [];
  if (scene.files?.[0]) {
    const file = scene.files[0];
    // Extract container format from file path (e.g., ".mp4" -> "mp4")
    const container = file.path ? file.path.split('.').pop()?.toLowerCase() || 'mp4' : 'mp4';

    // Get base URL for absolute stream URLs - Jellyfin clients need absolute URLs
    const baseUrl = process.env.PUBLIC_URL || process.env.LOCAL_ADDRESS || '';
    const streamPath = `/jellyfin/Videos/${scene.id}/stream`;

    mediaSources.push({
      Id: scene.id,
      Name: scene.title || 'Video',
      // Path is relative, DirectStreamUrl is absolute - clients use different fields
      Path: streamPath,
      Protocol: 'Http',
      Type: 'Default',
      Container: container,
      Size: file.size || 0,
      RunTimeTicks: durationTicks,
      SupportsDirectPlay: true,
      SupportsDirectStream: true,
      SupportsTranscoding: false,
      VideoType: 'VideoFile',
      MediaStreams: buildMediaStreams(file),
      // Absolute URLs for clients that need them (Vidhub, Infuse, etc.)
      // DirectStreamUrl is the primary field clients use for playback
      DirectStreamUrl: baseUrl ? `${baseUrl}${streamPath}` : streamPath,
      // Some clients look for these alternate fields
      DirectPlayUrl: baseUrl ? `${baseUrl}${streamPath}` : streamPath,
      TranscodingUrl: null,
      TranscodingSubProtocol: null,
      TranscodingContainer: null,
      // Additional fields for better client compatibility
      IsRemote: false,
      ReadAtNativeFramerate: false,
      IgnoreDts: false,
      IgnoreIndex: false,
      GenPtsInput: false,
      SupportsProbing: true,
      IsInfiniteStream: false,
      RequiresOpening: false,
      RequiresClosing: false,
      RequiresLooping: false,
      DefaultAudioStreamIndex: 1,
      DefaultSubtitleStreamIndex: -1,
    });
  }

  return {
    // Core identity
    Id: scene.id,
    ServerId: getServerId(),
    Name: scene.title || 'Untitled',
    OriginalTitle: scene.title,

    // Type info
    Type: 'Movie',
    MediaType: 'Video',
    IsFolder: false,

    // Timing
    RunTimeTicks: durationTicks,
    PremiereDate: scene.date ? new Date(scene.date).toISOString() : null,
    ProductionYear: scene.date ? new Date(scene.date).getFullYear() : null,
    DateCreated: scene.created_at ? new Date(scene.created_at).toISOString() : null,

    // Content
    Overview: scene.details || '',
    Tagline: scene.studio?.name || '',

    // Relationships
    Studios: scene.studio
      ? [
          {
            Name: scene.studio.name,
            Id: `studio-${scene.studio.id}`,
          },
        ]
      : [],

    People: (scene.performers || []).map((p) => ({
      Name: p.name,
      Id: `performer-${p.id}`,
      Type: 'Actor',
      Role: '',
      PrimaryImageTag: p.image_path ? p.id : null,
    })),

    Genres: (scene.tags || []).map((t) => t.name),
    GenreItems: (scene.tags || []).map((t) => ({
      Name: t.name,
      Id: `tag-${t.id}`,
    })),

    // Images - always include backdrop since Stash generates screenshots
    ImageTags: imageTags,
    BackdropImageTags: [scene.id],

    // User data (playback progress + favorites)
    UserData: {
      PlaybackPositionTicks: positionTicks,
      PlayCount: playbackProgress?.completed ? 1 : 0,
      Played: playbackProgress?.completed || false,
      PlayedPercentage: durationTicks > 0 ? (positionTicks / durationTicks) * 100 : 0,
      IsFavorite: isFavorite,
      Key: scene.id,
      UnplayedItemCount: playbackProgress?.completed ? 0 : 1,
    },

    // Media info
    MediaSources: mediaSources,
    VideoType: 'VideoFile',
    LocationType: 'Remote',

    // Capabilities
    SupportsSync: downloadsEnabled,
    CanDownload: downloadsEnabled,
    CanDelete: false,
    HasSubtitles: !!scene.captions?.length,

    // Compatibility fields
    Container: scene.files?.[0]?.video_codec || 'mp4',
    SortName: (scene.title || 'Untitled').toLowerCase(),
    ForcedSortName: null,
    ExternalUrls: [],
    Path: null,
    EnableMediaSourceDisplay: true,
    ChannelId: null,
    ChannelName: null,
  };
}

/**
 * Build media streams array from Stash file info
 */
function buildMediaStreams(file) {
  const streams = [];

  // Video stream
  if (file.video_codec) {
    streams.push({
      Index: 0,
      Type: 'Video',
      Codec: file.video_codec,
      Width: file.width || 1920,
      Height: file.height || 1080,
      AspectRatio: file.width && file.height ? `${file.width}:${file.height}` : '16:9',
      BitRate: file.bit_rate,
      FrameRate: file.frame_rate,
      IsDefault: true,
      IsForced: false,
      IsInterlaced: false,
      IsExternal: false,
    });
  }

  // Audio stream
  if (file.audio_codec) {
    streams.push({
      Index: 1,
      Type: 'Audio',
      Codec: file.audio_codec,
      Channels: 2,
      SampleRate: 48000,
      IsDefault: true,
      IsForced: false,
      IsExternal: false,
    });
  }

  return streams;
}

/**
 * Transform Stash performer to Jellyfin person
 */
export function stashPerformerToJellyfinPerson(performer) {
  return {
    Id: `performer-${performer.id}`,
    ServerId: getServerId(),
    Name: performer.name,
    Type: 'Person',
    PrimaryImageTag: performer.image_path ? performer.id : null,
    ImageTags: performer.image_path ? { Primary: performer.id } : {},
    Overview: performer.details || '',
    PremiereDate: performer.birthdate ? new Date(performer.birthdate).toISOString() : null,
    ProductionLocations: performer.country ? [performer.country] : [],
    SortName: performer.name?.toLowerCase(),
  };
}

/**
 * Transform Stash studio to Jellyfin studio
 */
export function stashStudioToJellyfinStudio(studio) {
  return {
    Id: `studio-${studio.id}`,
    ServerId: getServerId(),
    Name: studio.name,
    Type: 'Studio',
    PrimaryImageTag: studio.image_path ? studio.id : null,
    ImageTags: studio.image_path ? { Primary: studio.id } : {},
    Overview: studio.details || '',
    SortName: studio.name?.toLowerCase(),
  };
}

/**
 * Transform Stash tag to Jellyfin genre
 */
export function stashTagToJellyfinGenre(tag) {
  return {
    Id: `tag-${tag.id}`,
    ServerId: getServerId(),
    Name: tag.name,
    Type: 'Genre',
    SortName: tag.name?.toLowerCase(),
  };
}

/**
 * Transform a locally stored favorite to a minimal Jellyfin item
 * Used when we don't want to fetch full scene data from Stash
 * @param {object} favorite - Local favorite data { id, title, addedAt, studio, performers, tags }
 * @param {object} options - Optional parameters
 * @param {boolean} options.downloadsEnabled - Whether downloads are enabled for this server
 * @returns {object} Jellyfin-compatible item
 */
export function localFavoriteToJellyfinItem(favorite, options = {}) {
  const { downloadsEnabled = false } = options;
  return {
    Id: favorite.id,
    ServerId: getServerId(),
    Name: favorite.title || 'Unknown',
    OriginalTitle: favorite.title,
    Type: 'Movie',
    MediaType: 'Video',
    IsFolder: false,

    // Relationships
    Studios: favorite.studio
      ? [
          {
            Name: favorite.studio.name,
            Id: `studio-${favorite.studio.id}`,
          },
        ]
      : [],

    People: (favorite.performers || []).map((p) => ({
      Name: p.name,
      Id: `performer-${p.id}`,
      Type: 'Actor',
      Role: '',
    })),

    Genres: (favorite.tags || []).map((t) => t.name),
    GenreItems: (favorite.tags || []).map((t) => ({
      Name: t.name,
      Id: `tag-${t.id}`,
    })),

    // Images - assume screenshot exists
    ImageTags: {
      Primary: favorite.id,
      Backdrop: favorite.id,
    },
    BackdropImageTags: [favorite.id],

    // User data - mark as favorite
    UserData: {
      PlaybackPositionTicks: 0,
      PlayCount: 0,
      Played: false,
      PlayedPercentage: 0,
      IsFavorite: true,
      Key: favorite.id,
      UnplayedItemCount: 1,
    },

    // Basic video properties
    VideoType: 'VideoFile',
    LocationType: 'Remote',
    SupportsSync: downloadsEnabled,
    CanDownload: downloadsEnabled,
    CanDelete: false,

    // Date added as favorite
    DateCreated: favorite.addedAt ? new Date(favorite.addedAt).toISOString() : null,
  };
}

/**
 * Build library views (collections) response
 */
export function buildLibraryViews(_userId) {
  const serverId = getServerId();
  const items = [
    {
      Id: 'scenes-library',
      ServerId: serverId,
      Name: 'Scenes',
      Type: 'CollectionFolder',
      CollectionType: 'movies',
      Etag: 'scenes-library-etag',
      IsFolder: true,
      ChildCount: 0,
      SortName: 'scenes',
      DisplayPreferencesId: 'scenes-library',
      // Additional fields Streamyfin may need
      BackdropImageTags: [],
      ImageBlurHashes: {},
      ImageTags: {},
      LocationType: 'FileSystem',
      MediaType: 'Unknown',
      Path: '/scenes',
      EnableMediaSourceDisplay: true,
      UserData: {
        PlaybackPositionTicks: 0,
        PlayCount: 0,
        IsFavorite: false,
        Played: false,
        Key: 'scenes-library',
        ItemId: 'scenes-library',
        UnplayedItemCount: 0,
        PlayedPercentage: 0,
      },
    },
  ];

  return {
    Items: items,
    TotalRecordCount: items.length,
    StartIndex: 0,
  };
}

/**
 * Build authenticated user response
 * @param {string} userId - User ID
 * @param {string} email - User email
 * @param {object} deviceToken - Device token info
 * @param {object} options - Optional parameters
 * @param {boolean} options.downloadsEnabled - Whether downloads are enabled for this server
 */
export function buildAuthenticatedUser(userId, email, deviceToken, options = {}) {
  const { downloadsEnabled = false } = options;
  return {
    User: {
      Name: email || 'User',
      ServerId: getServerId(),
      Id: userId,
      HasPassword: true,
      HasConfiguredPassword: true,
      HasConfiguredEasyPassword: false,
      EnableAutoLogin: false,
      LastLoginDate: new Date().toISOString(),
      LastActivityDate: new Date().toISOString(),
      Configuration: {
        PlayDefaultAudioTrack: true,
        SubtitleLanguagePreference: '',
        DisplayMissingEpisodes: false,
        GroupedFolders: [],
        SubtitleMode: 'Default',
        DisplayCollectionsView: false,
        EnableLocalPassword: false,
        OrderedViews: [],
        LatestItemsExcludes: [],
        MyMediaExcludes: [],
        HidePlayedInLatest: true,
        RememberAudioSelections: true,
        RememberSubtitleSelections: true,
        EnableNextEpisodeAutoPlay: true,
      },
      Policy: {
        IsAdministrator: false,
        IsHidden: false,
        IsDisabled: false,
        BlockedTags: [],
        EnableUserPreferenceAccess: true,
        AccessSchedules: [],
        BlockUnratedItems: [],
        EnableRemoteControlOfOtherUsers: false,
        EnableSharedDeviceControl: true,
        EnableRemoteAccess: true,
        EnableLiveTvManagement: false,
        EnableLiveTvAccess: false,
        EnableMediaPlayback: true,
        EnableAudioPlaybackTranscoding: true,
        EnableVideoPlaybackTranscoding: true,
        EnablePlaybackRemuxing: true,
        ForceRemoteSourceTranscoding: false,
        EnableContentDeletion: false,
        EnableContentDeletionFromFolders: [],
        EnableContentDownloading: downloadsEnabled,
        EnableSyncTranscoding: true,
        EnableMediaConversion: false,
        EnabledDevices: [],
        EnableAllDevices: true,
        EnabledChannels: [],
        EnableAllChannels: true,
        EnabledFolders: [],
        EnableAllFolders: true,
        InvalidLoginAttemptCount: 0,
        LoginAttemptsBeforeLockout: -1,
        MaxActiveSessions: 0,
        EnablePublicSharing: true,
        BlockedMediaFolders: [],
        BlockedChannels: [],
        RemoteClientBitrateLimit: 0,
        AuthenticationProviderId: 'Device.Token',
        PasswordResetProviderId: 'Device.Token',
        SyncPlayAccess: 'CreateAndJoinGroups',
      },
    },
    AccessToken: deviceToken.accessToken || deviceToken.tokenId,
    ServerId: getServerId(),
  };
}

/**
 * Build playback info response
 */
export function buildPlaybackInfo(scene, playbackProgress = null) {
  const item = stashSceneToJellyfinItem(scene, { playbackProgress });

  return {
    MediaSources: item.MediaSources,
    PlaySessionId: crypto.randomUUID(),
  };
}

export default {
  TICKS_PER_SECOND,
  getServerId,
  getServerInfo,
  secondsToTicks,
  ticksToSeconds,
  stashSceneToJellyfinItem,
  stashPerformerToJellyfinPerson,
  stashStudioToJellyfinStudio,
  stashTagToJellyfinGenre,
  buildLibraryViews,
  buildAuthenticatedUser,
  buildPlaybackInfo,
};
