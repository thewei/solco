// Solco app configuration. All surfaces (Workspace, Chat, Composer,
// Assistants, Feedback, Sessions, Settings) render natively in MyGo.
export default {
  name: "Solco",
  identifier: "com.whstudio.solco",
  version: "0.15.2",
  // solco://reveal?session=&workspace=&tab= — see internal/nativeui/external_reveal.go.
  urlSchemes: ["solco"],
  out: "build",
  icon: "resources/icon.png",

  updates: {
    publicKey: "MqdM0/CqkQ2NmX0RpMrNm1CzCnUXLt55Z/bZq+zhk8w=",
    github: "thewei/solco",
  },

  macos: {
    minimumSystemVersion: "13.0",
    infoPlist: {
      NSMicrophoneUsageDescription: "Solco uses the microphone for chat voice dictation.",
      CFBundleDocumentTypes: [
        {
          CFBundleTypeName: "Folder",
          CFBundleTypeRole: "Viewer",
          LSHandlerRank: "Alternate",
          LSItemContentTypes: ["public.folder"],
        },
        {
          CFBundleTypeName: "Terminal Command",
          CFBundleTypeRole: "Editor",
          LSHandlerRank: "Alternate",
          CFBundleTypeExtensions: ["command", "tool"],
          LSItemContentTypes: ["com.apple.terminal.shell-script"],
        },
        {
          CFBundleTypeName: "Shell Script",
          CFBundleTypeRole: "Editor",
          LSHandlerRank: "Alternate",
          CFBundleTypeExtensions: ["sh", "zsh", "bash"],
          LSItemContentTypes: ["public.shell-script"],
        },
        {
          CFBundleTypeName: "Unix Executable",
          CFBundleTypeRole: "Viewer",
          LSHandlerRank: "Alternate",
          LSItemContentTypes: ["public.unix-executable"],
        },
      ],
    },
  },
};
