#!/usr/bin/env python3
"""Map every part of the reference checkout onto its twitg0 counterpart.

The checkout is the one tools/sync_upstream.py reads (see its docstring).

    python3 tools/coverage.py /path/to/checkout                 # summary; exit 1 if anything is missing
    python3 tools/coverage.py /path/to/checkout --markdown map.md  # the full map as a table

The reference sources are only parsed (ast), never executed. Checked:

  endpoints  every GraphQL query id and REST URL is in internal/api
  features   every feature map matches internal/api, flag for flag
  members    every public method, property and attribute of every upstream
             class (the Client, the models, the Spaces APIs) maps to a Go
             function, method or field - by name, through MAP below, as
             internal plumbing (INTERNAL), or as a deliberate exclusion
             with its reason (EXCLUDED; the goal is none)
  errors     every exception class maps to a Go sentinel error
  functions  every module-level function maps to a Go function, exported
             or internal (FUNCTIONS)

Run it after tools/sync_upstream.py: a new upstream method shows up here as
MISSING until it is ported or listed in MAP / EXCLUDED.
"""
import ast
import glob
import os
import re
import sys

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))

# Client methods, by upstream name -> Go function or method.
CLIENT_MAP = {
    'add_list_member': 'lists.AddMember',
    'add_members_to_group': 'dm.AddGroupMembers',
    'add_reaction_to_message': 'dm.AddReaction',
    'block_user': 'users.Block',
    'bookmark_tweet': 'bookmarks.Add',
    'change_group_name': 'dm.ChangeGroupName',
    'check_media_status': 'media.CheckStatus',
    'create_bookmark_folder': 'bookmarks.CreateFolder',
    'create_group': 'dm.CreateGroup',
    'create_list': 'lists.Create',
    'create_media_metadata': 'media.CreateMetadata',
    'create_poll': 'tweets.CreatePoll',
    'create_scheduled_tweet': 'tweets.CreateScheduled',
    'create_tweet': 'tweets.Create',
    'delete_all_bookmarks': 'bookmarks.DeleteAll',
    'delete_bookmark': 'bookmarks.Delete',
    'delete_bookmark_folder': 'bookmarks.DeleteFolder',
    'delete_dm': 'dm.Delete',
    'delete_dm_conversation': 'dm.DeleteConversation',
    'delete_list': 'lists.Delete',
    'delete_list_banner': 'lists.DeleteBanner',
    'delete_retweet': 'tweets.DeleteRetweet',
    'delete_scheduled_tweet': 'tweets.DeleteScheduled',
    'delete_tweet': 'tweets.Delete',
    'edit_bookmark_folder': 'bookmarks.EditFolder',
    'edit_list': 'lists.Edit',
    'edit_list_banner': 'lists.EditBanner',
    'favorite_tweet': 'tweets.Favorite',
    'follow_user': 'users.Follow',
    'get_about_account': 'users.GetAboutAccount',
    'get_available_locations': 'trends.GetLocations',
    'get_blocked_users': 'users.GetBlocked',
    'get_bookmark_folders': 'bookmarks.GetFolders',
    'get_bookmarks': 'bookmarks.Get',
    'get_communities_timeline': 'communities.GetTimeline',
    'get_community': 'communities.Get',
    'get_community_members': 'communities.GetMembers',
    'get_community_moderators': 'communities.GetModerators',
    'get_community_note': 'tweets.GetCommunityNote',
    'get_community_tweets': 'communities.GetTweets',
    'get_dm_history': 'dm.GetHistory',
    'get_dm_inbox': 'dm.GetInbox',
    'get_explore_page': 'trends.GetExplorePage',
    'get_favoriters': 'tweets.GetFavoriters',
    'get_followers_ids': 'users.GetFollowerIDs',
    'get_friends_ids': 'users.GetFriendIDs',
    'get_group': 'dm.GetGroup',
    'get_group_dm_history': 'dm.GetGroupHistory',
    'get_latest_followers': 'users.GetLatestFollowers',
    'get_latest_friends': 'users.GetLatestFriends',
    'get_latest_timeline': 'timelines.GetLatest',
    'get_list': 'lists.Get',
    'get_list_members': 'lists.GetMembers',
    'get_list_subscribers': 'lists.GetSubscribers',
    'get_list_tweets': 'lists.GetTweets',
    'get_lists': 'lists.GetAll',
    'get_muted_users': 'users.GetMuted',
    'get_notifications': 'notifications.Get',
    'get_place': 'geo.GetPlace',
    'get_place_trends': 'trends.GetPlaceTrends',
    'get_retweeters': 'tweets.GetRetweeters',
    'get_scheduled_tweets': 'tweets.GetScheduled',
    'get_similar_tweets': 'tweets.GetSimilar',
    'get_streaming_session': 'streaming.Open',
    'get_thread': 'tweets.GetThread',
    'get_timeline': 'timelines.GetHome',
    'get_trends': 'trends.Get',
    'get_tweet_by_id': 'tweets.GetByID',
    'get_tweet_by_url': 'tweets.GetByURL',
    'get_tweets_by_ids': 'tweets.GetByIDs',
    'get_user_by_id': 'users.GetByID',
    'get_user_by_screen_name': 'users.GetByScreenName',
    'get_user_followers': 'users.GetFollowers',
    'get_user_followers_you_know': 'users.GetFollowersYouKnow',
    'get_user_following': 'users.GetFollowing',
    'get_user_highlights_tweets': 'timelines.GetUserHighlights',
    'get_user_lists': 'lists.GetUserLists',
    'get_user_mentions': 'search.GetUserMentions',
    'get_user_spotlights': 'users.GetSpotlights',
    'get_user_subscriptions': 'users.GetSubscriptions',
    'get_user_tweets': 'timelines.GetUserTweets',
    'get_user_verified_followers': 'users.GetVerifiedFollowers',
    'join_community': 'communities.Join',
    'leave_community': 'communities.Leave',
    'mute_user': 'users.Mute',
    'pin_tweet': 'tweets.Pin',
    'remove_list_member': 'lists.RemoveMember',
    'remove_reaction_from_message': 'dm.RemoveReaction',
    'request_to_join_community': 'communities.RequestToJoin',
    'retweet': 'tweets.Retweet',
    'reverse_geocode': 'geo.Reverse',
    'search_community': 'communities.Search',
    'search_community_tweet': 'communities.SearchTweets',
    'search_geo': 'geo.Search',
    'search_list': 'lists.Search',
    'search_tweet': 'search.Tweets',
    'search_tweets_by_date': 'search.TweetsByDate',
    'search_user': 'search.Users',
    'send_dm': 'dm.Send',
    'send_dm_to_group': 'dm.SendToGroup',
    'unblock_user': 'users.Unblock',
    'unfavorite_tweet': 'tweets.Unfavorite',
    'unfollow_user': 'users.Unfollow',
    'unmute_user': 'users.Unmute',
    'unpin_tweet': 'tweets.Unpin',
    'update_profile': 'users.UpdateProfile',
    'upload_media': 'media.Upload',
    'vote': 'tweets.Vote',
}

CLIENT_MAP.update({
    'rate_limit_remaining': 'twitg0.Client.RateLimitRemaining',
    'rate_limit_reset': 'twitg0.Client.RateLimitReset',
    'proxy': 'twitg0.Client.Proxy',
    'logout': 'twitg0.Client.Logout',
    'refresh_transaction': 'twitg0.Client.RefreshTransaction',
    'get_cookies': 'twitg0.Client.Cookies',
    'save_cookies': 'twitg0.Client.SaveCookies',
    'set_cookies': 'twitg0.Client.SetCookies',
    'load_cookies': 'twitg0.Client.LoadCookies',
    'set_delegate_account': 'twitg0.Client.SetDelegateAccount',
    'user_id': 'twitg0.Client.UserID',
    'user': 'users.Me',
    'is_logged_in': 'twitg0.Client.IsLoggedIn',
})

# Upstream class -> Go type its members map onto by name.
CLASSES = {
    'client/client.py:Client': None,  # CLIENT_MAP
    'guest/client.py:GuestClient': None,  # CLIENT_MAP, then GUEST_MAP
    'guest/tweet.py:Tweet': 'tweets.Tweet',
    'guest/user.py:User': 'users.User',
    'tweet.py:Tweet': 'tweets.Tweet',
    'tweet.py:ScheduledTweet': 'tweets.ScheduledTweet',
    'tweet.py:Poll': 'tweets.Poll',
    'tweet.py:CommunityNote': 'tweets.CommunityNote',
    'tweet.py:Article': 'tweets.Article',
    'user.py:User': 'users.User',
    'list.py:List': 'lists.List',
    'community.py:Community': 'communities.Community',
    'community.py:CommunityMember': 'communities.CommunityMember',
    'community.py:CommunityCreator': 'communities.CommunityCreator',
    'community.py:CommunityRule': 'communities.CommunityRule',
    'message.py:Message': 'dm.Message',
    'message.py:Conversation': 'dm.Conversation',
    'group.py:Group': 'dm.Group',
    'group.py:GroupMessage': 'dm.GroupMessage',
    'notification.py:Notification': 'notifications.Notification',
    'trend.py:Trend': 'trends.Trend',
    'trend.py:PlaceTrend': 'trends.PlaceTrend',
    'trend.py:PlaceTrends': 'trends.PlaceTrends',
    'trend.py:Location': 'trends.Location',
    'geo.py:Place': 'geo.Place',
    'media.py:Media': 'media.Media',
    'media.py:Photo': 'media.Media',
    'media.py:Video': 'media.Media',
    'media.py:AnimatedGif': 'media.Media',
    'media.py:Stream': 'media.Stream',
    'bookmark.py:BookmarkFolder': 'bookmarks.BookmarkFolder',
    'streaming.py:StreamingSession': 'streaming.StreamingSession',
    'streaming.py:Payload': 'streaming.Payload',
    'streaming.py:ConfigEvent': 'streaming.ConfigEvent',
    'streaming.py:SubscriptionsEvent': 'streaming.SubscriptionsEvent',
    'streaming.py:TweetEngagementEvent': 'streaming.TweetEngagementEvent',
    'streaming.py:DMUpdateEvent': 'streaming.DMUpdateEvent',
    'streaming.py:DMTypingEvent': 'streaming.DMTypingEvent',
    'streaming.py:Topic': 'streaming',
    'spaces.py:Space': 'spaces.Space',
    'spaces.py:SpaceStream': 'spaces.SpaceStream',
    'spaces.py:ChatMessage': 'spaces.ChatMessage',
    'spaces.py:SpaceChat': 'spaces.SpaceChat',
    'spaces.py:Spaces': 'spaces.Spaces',
    'spaces.py:ProxseeApi': 'spaces.ProxseeAPI',
    'spaces.py:ChatmanApi': 'spaces.ChatmanAPI',
    'spaces.py:SpaceState': 'spaces.SpaceState',
    'spaces.py:SpaceRole': 'spaces.SpaceRole',
    'spaces.py:JanusClient': 'spaces/voice.JanusClient',
    'spaces.py:SpaceVoiceSession': 'spaces/voice.Session',
    'utils.py:Result': 'twitg0.Result',
    'utils.py:SearchOptions': 'search.Options',
    'utils.py:Flow': 'login.Flow',
    'tweet.py:TweetTombstone': 'tweets.TweetTombstone',
    '_captcha/base.py:UnlockHTML': 'captcha.UnlockHTML',
    '_captcha/base.py:CaptchaSolver': 'captcha',
    '_captcha/capsolver.py:Capsolver': 'captcha.Capsolver',
    'x_client_transaction/transaction.py:ClientTransaction': 'transaction.ClientTransaction',
}

# Members whose Go name or home differs.
MAP = {
    'tweet.py:Tweet': {
        'created_at_datetime': 'tweets.Tweet.CreatedAtTime',
        'bookmark': 'bookmarks.Add',
        'delete_bookmark': 'bookmarks.Delete',
        'community': 'communities.FromTweet',
    },
    'guest/tweet.py:Tweet': {'created_at_datetime': 'tweets.Tweet.CreatedAtTime'},
    'user.py:User': {
        'created_at_datetime': 'users.User.CreatedAtTime',
        'get_tweets': 'timelines.GetUserTweets',
        'get_highlights_tweets': 'timelines.GetUserHighlights',
        'send_dm': 'dm.Send',
        'get_dm_history': 'dm.GetHistory',
    },
    'guest/user.py:User': {
        'created_at_datetime': 'users.User.CreatedAtTime',
        'get_tweets': 'timelines.GetUserTweets',
        'get_highlights_tweets': 'timelines.GetUserHighlights',
    },
    'list.py:List': {'created_at_datetime': 'lists.List.CreatedAtTime'},
    'community.py:CommunityMember': {'profile_image_url_https': 'communities.CommunityMember.ProfileImageURL'},
    'trend.py:Location': {'placeType': 'trends.Location.PlaceTypeCode'},
    'client/client.py:Client': {
        'language': 'twitg0.WithLanguage', 'spaces': 'spaces.New', 'login': 'login.Login',
        'unlock': 'twitg0.Client.Unlock', 'captcha_solver': 'captcha.Use',
    },
    '_captcha/base.py:CaptchaSolver': {
        'CAPTCHA_URL': 'captcha.URL', 'CAPTCHA_SITE_KEY': 'captcha.SiteKey',
        'get_unlock_html': 'captcha.GetUnlockHTML', 'confirm_unlock': 'captcha.ConfirmUnlock',
        'ui_metrix': 'captcha.UIMetrix', 'client': 'captcha.Use', 'max_attempts': 'captcha.Capsolver.MaxAttempts',
    },
    'x_client_transaction/transaction.py:ClientTransaction': {
        'is_inited': 'transaction.ClientTransaction.Inited',
        'generate_transaction_id': 'transaction.ClientTransaction.Generate',
    },
    'guest/client.py:GuestClient': {'language': 'twitg0.WithLanguage', 'activate': 'twitg0.Client.Activate'},
    'group.py:Group': {'change_name': 'dm.Group.ChangeName'},
    'media.py:Video': {'video_info': 'media.Media.VideoInfo'},
    'media.py:AnimatedGif': {'video_info': 'media.Media.VideoInfo'},
    'media.py:Photo': {'features': 'media.Media.Features'},
    'community.py:Community': {'members_facepile_results': 'communities.Community.MembersFacepile'},
    'spaces.py:Space': {'data': 'spaces.Space.Raw'},
    'utils.py:Flow': {
        'execute_task': 'login.Flow.ExecuteTask', 'sso_init': 'login.Flow.SSOInit',
        'token': 'login.Flow.Token', 'task_id': 'login.Flow.TaskID',
    },
    'streaming.py:Topic': {
        'tweet_engagement': 'streaming.TopicTweetEngagement',
        'dm_update': 'streaming.TopicDMUpdate',
        'dm_typing': 'streaming.TopicDMTyping',
    },
    'spaces.py:Spaces': {
        'get_space_by_url': 'spaces.Spaces.GetSpaceByURL', 'aclose': 'spaces.Spaces.Close',
        'speak': 'spaces/voice.Speak', 'host': 'spaces/voice.Host', 'listen': 'spaces/voice.Listen',
    },
    'spaces.py:SpaceVoiceSession': {
        'periscope_user_id': 'spaces/voice.SessionOptions.PeriscopeUserID', 'room_id': 'spaces/voice.SessionOptions.RoomID',
        'stream_name': 'spaces/voice.SessionOptions.StreamName', 'session_uuid': 'spaces/voice.SessionOptions.SessionUUID',
        'display': 'spaces/voice.SessionOptions.Display', 'on_audio_track': 'spaces/voice.SessionOptions.OnAudioTrack',
    },
    'spaces.py:JanusClient': {'janus_url': 'spaces/voice.JanusClient.JanusURL'},
    'utils.py:Result': {'next': 'twitg0.Result.Next', 'previous': 'twitg0.Result.Previous'},
}

# Deliberately not ported, with the reason.

# Present in Go but deliberately not public: the plumbing lives in
# internal/core (and internal/api); feature packages use it, callers do not.
INTERNAL = {
    'client/client.py:Client': {
        'request': 'core.Session.Request', 'get': 'core.Session.Get', 'post': 'core.Session.Post',
        'client_transaction': 'core.Session (transaction id)', 'gql': 'core.Session.GQLGet / GQLPost',
        'v11': 'core.Session.Get / Post', 'http': 'core.Session.Transport',
    },
    'guest/client.py:GuestClient': {
        'request': 'core.Session.Request', 'get': 'core.Session.Get', 'post': 'core.Session.Post',
        'client_transaction': 'core.Session (transaction id)', 'gql': 'core.Session.GQLGet / GQLPost',
        'v11': 'core.Session.Get / Post', 'http': 'core.Session.Transport',
    },
    'spaces.py:SpaceStream': {'from_response': 'spaces.newSpaceStream'},
    'spaces.py:ChatMessage': {'from_payload': 'spaces chat parsing'},
    'utils.py:Result': {'empty': 'core.EmptyResult'},
    'x_client_transaction/transaction.py:ClientTransaction': {
        'logged_out': 'transaction.ClientTransaction.loggedOut',
        'home_page_response': 'transaction.homePage', 'key': 'transaction.ClientTransaction.keyBytes',
        'key_bytes': 'transaction.ClientTransaction.keyBytes', 'animation_key': 'transaction.ClientTransaction.animKey',
        'check_home_page_status': 'transaction.checkHomePageStatus', 'get_indices': 'transaction.ClientTransaction.getIndices',
        'find_x_web_entry': 'transaction.findXWebEntry', 'get_x_web_indices': 'transaction.getXWebIndices',
        'validate_response': 'transaction.FetchHomePage (html.Parse)', 'get_key': 'transaction.getKey',
        'get_key_bytes': 'transaction.getKey (base64)', 'get_frames': 'transaction.frames2D',
        'get_2d_array': 'transaction.frames2D', 'solve': 'transaction.solve', 'animate': 'transaction.animate',
        'get_animation_key': 'transaction.animationKey',
        'ADDITIONAL_RANDOM_NUMBER': 'transaction.additionalRandom', 'DEFAULT_KEYWORD': 'transaction.keyword',
        'DEFAULT_ROW_INDEX': 'transaction.indices', 'DEFAULT_KEY_BYTES_INDICES': 'transaction.indices',
    },
}
INTERNAL_CLASSES = {
    'spaces.py:_Http': 'spaces: requests go through core.Session',
    'client/client.py:_TransactionSession': 'core.Session + transaction package',
    'client/gql.py:Endpoint': 'internal/api (GraphQL endpoint constants)',
    'client/gql.py:GQLClient': 'core.Session.GQLGet / GQLPost',
    'client/v11.py:Endpoint': 'internal/api (REST endpoint constants)',
    'client/v11.py:V11Client': 'core.Session.Get / Post',
    'ui_metrics/dom.py:MockElement': 'uimetrics.mockElement (the goja mock DOM)',
    'ui_metrics/dom.py:MockDocument': 'uimetrics.mockDocument (the goja mock DOM)',
    'x_client_transaction/cubic_curve.py:Cubic': 'transaction.cubic',
}
EXCLUDED = {
}
EXCLUDED_CLASSES = {}

# Module-level functions -> Go function. An exported target must exist; an
# internal one (lower-case name) must be defined in that package's sources.
FUNCTIONS = {
    'errors.py:raise_exceptions_from_response': 'core.ErrorFromBody',
    'tweet.py:tweet_from_data': 'tweets.tweetFromResult',
    'guest/client.py:tweet_from_data': 'tweets.tweetFromResult',
    'utils.py:find_dict': 'jsonx.FindAll',
    'utils.py:httpx_transport_to_url': 'core.Session.Proxy',
    'utils.py:get_query_id': 'core.Session.GQLPost',
    'utils.py:timestamp_to_datetime': 'jsonx.ParseTime',
    'utils.py:build_tweet_data': 'tweets.buildTweetData',
    'utils.py:build_user_data': 'users.buildUserData',
    'utils.py:flatten_params': 'core.Session.GQLGet',
    'utils.py:b64_to_str': 'communities.newCommunityCreator',
    'utils.py:find_entry_by_type': 'jsonx.FindEntryByType',
    'utils.py:build_query': 'search.BuildQuery',
    'utils.py:first_dict': 'jsonx.FindFirst',
    'utils.py:last_cursor': 'jsonx.LastCursor',
    'utils.py:cursor_at': 'jsonx.CursorAt',
    'utils.py:subobject': 'jsonx.Map',
    'utils.py:fatal_errors': 'jsonx.FatalErrors',
    'utils.py:limited': 'jsonx.Limited',
    '_captcha/base.py:parse_unlock_html': 'captcha.ParseUnlockHTML',
    'ui_metrics/__init__.py:solve_ui_metrics': 'login.SolveUIMetrics',
    'x_client_transaction/interpolate.py:interpolate': 'transaction.interpolate',
    'x_client_transaction/interpolate.py:interpolate_num': 'transaction.interpolate',
    'x_client_transaction/rotation.py:convert_rotation_to_matrix': 'transaction.rotationMatrix',
    'x_client_transaction/rotation.py:convertRotationToMatrix': 'transaction.rotationMatrix6',
    'x_client_transaction/utils.py:page_headers': 'transaction.PageHeaders',
    'x_client_transaction/utils.py:fetch_home_page': 'transaction.FetchHomePage',
    'x_client_transaction/utils.py:handle_x_migration': 'transaction.FetchHomePage',
    'x_client_transaction/utils.py:float_to_hex': 'transaction.floatToHex',
    'x_client_transaction/utils.py:is_odd': 'transaction.isOdd',
    'x_client_transaction/utils.py:base64_encode': 'transaction.base64Encode',
    'x_client_transaction/utils.py:base64_decode': 'transaction.base64Decode',
}

# Exception class -> Go sentinel (package.Name).
ERRORS = {
    'TwitterException': 'twitg0.ErrTwitter',
    'ServerError': 'twitg0.ErrServer',
    'TweetNotAvailable': 'twitg0.ErrTweetUnavailable',
    'ClientTransactionError': 'twitg0.ErrClientTransaction',
    'SpaceError': 'spaces.ErrSpace',
    'ProxseeAuthError': 'spaces.ErrProxseeAuth',
}


def norm(name):
    return name.replace('_', '').lower()


def camel(name):
    return ''.join(p.capitalize() for p in name.lower().split('_'))


# --- Go side ---------------------------------------------------------------

def go_index():
    """package -> {'funcs': set, 'types': {Type: set(members)}}; names normalised."""
    idx = {}
    for path in glob.glob(os.path.join(ROOT, '**', '*.go'), recursive=True):
        if path.endswith('_test.go') or '/internal/' in path or '/examples/' in path:
            continue
        rel = os.path.relpath(os.path.dirname(path), ROOT)
        pkg = 'twitg0' if rel == '.' else rel.replace(os.sep, '/')
        src = open(path).read()
        p = idx.setdefault(pkg, {'funcs': set(), 'types': {}, 'names': {}})
        for name in re.findall(r'(?m)^func ([A-Z]\w*)', src):
            p['funcs'].add(norm(name))
        for recv, name in re.findall(r'(?m)^func \(\w+ \*?(\w+)(?:\[\w+\])?\) ([A-Z]\w*)', src):
            p['types'].setdefault(recv, set()).add(norm(name))
        for name in re.findall(r'(?m)^type ([A-Z]\w*)', src):
            p['types'].setdefault(name, set())
        for name, body in re.findall(r'(?ms)^type ([A-Z]\w*)(?:\[[^\]]*\])? (?:= \S+|struct \{\n(.*?)\n\})', src):
            members = p['types'].setdefault(name, set())
            for line in body.split('\n'):
                m = re.match(r'\t([A-Z]\w*(?:, [A-Z]\w*)*)\s+\S', line)
                if m:
                    members |= {norm(n) for n in m.group(1).split(', ')}
        for name in re.findall(r'(?m)^(?:\t|(?:var|const) )([A-Z]\w*)\s+(?:\w+\s+)?=', src):
            p['funcs'].add(norm(name))
    # Aliases of internal types: Result's methods live in internal/core.
    core = open(os.path.join(ROOT, 'internal', 'core', 'result.go')).read()
    idx['twitg0']['types'].setdefault('Result', set()).update(
        norm(n) for n in re.findall(r'(?m)^func \(r \*Result\[T\]\) ([A-Z]\w*)', core))
    idx['twitg0']['types']['Result'] |= {'items', 'nextcursor', 'previouscursor'}
    return idx


def go_has(idx, target):
    """target: pkg.Func, pkg.Type.Member or pkg.Type."""
    parts = target.split('.')
    pkg = idx.get(parts[0])
    if pkg is None:
        return False
    if len(parts) == 2:
        return norm(parts[1]) in pkg['funcs'] or parts[1] in pkg['types']
    return norm(parts[2]) in pkg['types'].get(parts[1], set())


# --- upstream side ---------------------------------------------------------

def upstream_classes(src):
    out = {}
    for path in glob.glob(os.path.join(src, '**', '*.py'), recursive=True):
        rel = os.path.relpath(path, src).replace(os.sep, '/')
        tree = ast.parse(open(path).read())
        for node in tree.body:
            if not isinstance(node, ast.ClassDef):
                continue
            members = []
            for item in node.body:
                if isinstance(item, (ast.FunctionDef, ast.AsyncFunctionDef)) and not item.name.startswith('_'):
                    members.append(item.name)
                elif isinstance(item, ast.Assign):
                    members += [t.id for t in item.targets if isinstance(t, ast.Name) and not t.id.startswith('_')]
                elif isinstance(item, ast.AnnAssign) and isinstance(item.target, ast.Name) and not item.target.id.startswith('_'):
                    members.append(item.target.id)
                if isinstance(item, ast.FunctionDef) and item.name == '__init__':
                    for a in ast.walk(item):
                        if (isinstance(a, ast.Attribute) and isinstance(a.value, ast.Name) and a.value.id == 'self'
                                and isinstance(a.ctx, ast.Store) and not a.attr.startswith('_')):
                            members.append(a.attr)
            bases = [b.id for b in node.bases if isinstance(b, ast.Name)]
            out[f'{rel}:{node.name}'] = (sorted(set(members)), bases)
    return out


def resolve(idx, key, member, gotype):
    """-> (status, go) where status is ported / renamed / excluded / MISSING."""
    if member in INTERNAL.get(key, {}):
        return 'internal', INTERNAL[key][member]
    if member in EXCLUDED.get(key, {}):
        return 'excluded', EXCLUDED[key][member]
    target = MAP.get(key, {}).get(member)
    if target is None and gotype is None:
        target = CLIENT_MAP.get(member)
    if target:
        return ('renamed', target) if go_has(idx, target) else ('MISSING', target + ' (not found)')
    if gotype is None:
        return 'MISSING', ''
    if '.' not in gotype:  # members are package-level functions
        return 'MISSING', ''
    pkg, typ = gotype.split('.')
    if norm(member) in idx.get(pkg, {}).get('types', {}).get(typ, set()):
        return 'ported', f'{gotype}.{camel(member)}'
    # Enum members: SpaceState.RUNNING -> SpaceStateRunning.
    if norm(typ + member) in idx.get(pkg, {}).get('funcs', set()):
        return 'ported', f'{pkg}.{typ}{camel(member)}'
    return 'MISSING', ''


def check_members(src, idx, rows):
    classes = upstream_classes(src)
    for key, (members, bases) in sorted(classes.items()):
        if key in INTERNAL_CLASSES:
            rows.append(('classes', key, '*', 'internal', INTERNAL_CLASSES[key]))
            continue
        if key in EXCLUDED_CLASSES:
            rows.append(('classes', key, '*', 'excluded', EXCLUDED_CLASSES[key]))
            continue
        if 'Exception' in bases or any(b.endswith(('Error', 'Exception')) or b in ERROR_NAMES for b in bases) or key.endswith(':TwitterException'):
            continue  # checked by check_errors
        if key not in CLASSES:
            rows.append(('classes', key, '*', 'MISSING', 'class not mapped'))
            continue
        gotype = CLASSES[key]
        if gotype and '.' in gotype and not go_has(idx, gotype):
            rows.append(('classes', key, '*', 'MISSING', gotype + ' (not found)'))
            continue
        for member in members:
            status, go = resolve(idx, key, member, gotype)
            rows.append(('members', key, member, status, go))


ERROR_NAMES = set()


def check_errors(src, idx, rows):
    for path in [os.path.join(src, 'errors.py'), os.path.join(src, 'spaces.py')]:
        tree = ast.parse(open(path).read())
        for node in tree.body:
            if not isinstance(node, ast.ClassDef):
                continue
            bases = [b.id for b in node.bases if isinstance(b, ast.Name)]
            if node.name != 'TwitterException' and not any(b in ERROR_NAMES or b.endswith(('Exception', 'Error')) for b in bases):
                continue
            ERROR_NAMES.add(node.name)
            target = ERRORS.get(node.name, 'twitg0.Err' + node.name)
            rows.append(('errors', os.path.basename(path), node.name,
                         'ported' if go_has(idx, target) else 'MISSING', target))


def go_defines(target):
    """Whether pkg.name (or pkg.Type.Member) is defined in the package's
    sources, exported or not; pkg is a directory under the repository or
    under internal/."""
    parts = target.split('.')
    for d in (parts[0], os.path.join('internal', parts[0])):
        files = [f for f in glob.glob(os.path.join(ROOT, d, '*.go')) if not f.endswith('_test.go')]
        if not files:
            continue
        src = '\n'.join(open(f).read() for f in files)
        name = parts[-1]
        if len(parts) == 3 and re.search(rf'(?m)^func \(\w+ \*?{parts[1]}\) {name}\(', src):
            return True
        if re.search(rf'(?m)^func {name}[\[(]|^type {name}\b|^\t{name}\s', src):
            return True
    return False


def upstream_functions(src):
    out = []
    for path in glob.glob(os.path.join(src, '**', '*.py'), recursive=True):
        rel = os.path.relpath(path, src).replace(os.sep, '/')
        for node in ast.parse(open(path).read()).body:
            if isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef)) and not node.name.startswith('_'):
                out.append(f'{rel}:{node.name}')
    return sorted(out)


def check_functions(src, idx, rows):
    for key in upstream_functions(src):
        target = FUNCTIONS.get(key)
        rel, name = key.split(':')
        if target is None:
            rows.append(('functions', rel, name, 'MISSING', 'function not mapped'))
        elif not go_defines(target):
            rows.append(('functions', rel, name, 'MISSING', target + ' (not found)'))
        elif go_has(idx, target):
            rows.append(('functions', rel, name, 'renamed', target))
        else:
            rows.append(('functions', rel, name, 'internal', target))


def check_api(src, rows):
    gql = open(os.path.join(src, 'client', 'gql.py')).read()
    v11 = open(os.path.join(src, 'client', 'v11.py')).read()
    go = open(os.path.join(ROOT, 'internal', 'api', 'endpoints.go')).read()
    have = dict(re.findall(r'(?m)^\t(GQL\w+)\s+= "https://" \+ Domain \+ "/i/api/graphql/([^"]+)"', go))
    for m in re.finditer(r"^    ([A-Z0-9_]+) = url\('([^']+)'\)", gql, re.M):
        name = 'GQL' + camel(m.group(1))
        status = 'ported' if have.get(name) == m.group(2) else 'MISSING'
        rows.append(('endpoints', 'GraphQL', m.group(2).split('/')[-1], status, f'api.{name}' + ('' if status == 'ported' else ' (absent or other query id)')))
    for m in re.finditer(r"^    ([A-Z0-9_]+) = f'([^']+)'", v11, re.M):
        name = 'V11' + camel(m.group(1))
        status = 'ported' if re.search(r'(?m)^\t' + name + r'\s+=', go) else 'MISSING'
        rows.append(('endpoints', 'REST', m.group(1).lower(), status, 'api.' + name))

    tree = ast.parse(open(os.path.join(src, 'constants.py')).read())
    consts = {}
    for node in tree.body:
        if isinstance(node, ast.Assign) and len(node.targets) == 1 and isinstance(node.targets[0], ast.Name):
            value = node.value
            if isinstance(value, ast.Dict):  # {**OTHER, 'k': v} spreads resolve from earlier maps
                merged = {}
                for k, v in zip(value.keys, value.values):
                    if k is None and isinstance(v, ast.Name):
                        merged.update(consts.get(v.id, {}))
                    elif k is not None:
                        try:
                            merged[ast.literal_eval(k)] = ast.literal_eval(v)
                        except ValueError:
                            pass
                consts[node.targets[0].id] = merged
    cgo = open(os.path.join(ROOT, 'internal', 'api', 'constants.go')).read()
    for name, flags in consts.items():
        goname = 'TimelineIDs' if name == 'TIMELINE_IDS' else camel(name)
        m = re.search(r'(?ms)^\t' + goname + r' = map\[string\](?:any|string)\{\n(.*?)\n\t\}', cgo)
        if not m:
            rows.append(('features', name, '*', 'MISSING', 'api.' + goname))
            continue
        body, wrong = m.group(1), []
        for k, v in flags.items():
            if isinstance(v, (dict, list)):
                continue
            lit = 'true' if v is True else 'false' if v is False else ('"%s"' % v if isinstance(v, str) else repr(v))
            if not re.search(r'"' + re.escape(k) + r'":\s+' + re.escape(lit) + ',', body):
                wrong.append(k)
        rows.append(('features', name, f'{len(flags)} flags', 'MISSING' if wrong else 'ported',
                     'api.' + goname + (' differs: ' + ', '.join(wrong) if wrong else '')))


def find_package(checkout):
    """The checkout's Python package: the directory holding client/gql.py."""
    for path in sorted(glob.glob(os.path.join(checkout, '*', 'client', 'gql.py'))):
        return os.path.dirname(os.path.dirname(path))
    sys.exit(f'{checkout}: no package with client/gql.py found')


def main():
    args = sys.argv[1:]
    md = None
    if '--markdown' in args:
        i = args.index('--markdown')
        md = args[i + 1]
        del args[i:i + 2]
    if len(args) != 1:
        sys.exit(__doc__)
    src = find_package(args[0])
    idx = go_index()
    rows = []
    check_api(src, rows)
    check_errors(src, idx, rows)
    check_members(src, idx, rows)
    check_functions(src, idx, rows)

    sections = ['endpoints', 'features', 'errors', 'classes', 'members', 'functions']
    for section in sections:
        part = [r for r in rows if r[0] == section]
        if not part:
            continue
        counts = {}
        for r in part:
            counts[r[3]] = counts.get(r[3], 0) + 1
        print(f'{section:10} ' + ', '.join(f'{k} {v}' for k, v in sorted(counts.items())))
    missing = [r for r in rows if r[3] == 'MISSING']
    for r in missing:
        print(f'MISSING  {r[1]} {r[2]}  {r[4]}')

    if md:
        with open(md, 'w') as f:
            f.write('# Coverage map\n\nGenerated by `tools/coverage.py`.\n\n')
            f.write('| Section | Upstream | Member | Status | Go |\n| --- | --- | --- | --- | --- |\n')
            for r in rows:
                f.write('| ' + ' | '.join(str(x).replace('|', '\\|') for x in r) + ' |\n')
        print('map written to', md)
    sys.exit(1 if missing else 0)


if __name__ == '__main__':
    main()
