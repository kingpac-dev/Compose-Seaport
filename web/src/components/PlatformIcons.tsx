import React from 'react';

interface IconProps {
  className?: string;
}

export function DockerLogoIcon({ className = 'h-7 w-7' }: IconProps) {
  return (
    <svg viewBox="0 0 32 32" fill="none" className={className} aria-hidden="true">
      <rect x="6" y="13" width="3.8" height="3.2" rx="0.5" fill="#22d3ee" />
      <rect x="10.6" y="13" width="3.8" height="3.2" rx="0.5" fill="#22d3ee" />
      <rect x="15.2" y="13" width="3.8" height="3.2" rx="0.5" fill="#22d3ee" />
      <rect x="10.6" y="9" width="3.8" height="3.2" rx="0.5" fill="#38bdf8" />
      <rect x="15.2" y="9" width="3.8" height="3.2" rx="0.5" fill="#38bdf8" />
      <rect x="15.2" y="5" width="3.8" height="3.2" rx="0.5" fill="#7dd3fc" />
      <path
        d="M28.6 15.8c-.9-.6-2.4-.8-3.6-.5-.3-1.4-1.2-2.6-2.2-3.3l-.5-.3-.3.5c-.6 1-.8 2.4-.4 3.6-.6.3-1.6.7-3 .7H3.1l-.1.7c-.2 2.4.4 5.1 2 7 1.7 2 4.3 3 7.7 3 6.9 0 12.1-3.1 14.7-9 1 .1 2.9 0 4-1.8l.2-.4-.6-.2-.4-.5z"
        fill="#06b6d4"
      />
      <circle cx="9.2" cy="21" r="1" fill="#020617" />
    </svg>
  );
}

export function DockerSwarmLogoIcon({ className = 'h-7 w-7' }: IconProps) {
  return (
    <svg viewBox="0 0 32 32" fill="none" className={className} aria-hidden="true">
      <rect x="5" y="14" width="3.5" height="3" rx="0.5" fill="#38bdf8" />
      <rect x="9.3" y="14" width="3.5" height="3" rx="0.5" fill="#38bdf8" />
      <rect x="13.6" y="14" width="3.5" height="3" rx="0.5" fill="#38bdf8" />
      <rect x="9.3" y="10.3" width="3.5" height="3" rx="0.5" fill="#7dd3fc" />
      <path
        d="M25.5 16.5c-.8-.5-2-.6-3-.4-.3-1.1-1-2.1-1.8-2.7l-.4-.3-.3.4c-.5.9-.6 2-.3 3-.5.3-1.3.5-2.5.5H3l-.1.6c-.1 2 .4 4.2 1.7 5.8 1.4 1.6 3.5 2.5 6.4 2.5 5.6 0 9.9-2.5 12.1-7.3.8.1 2.4 0 3.3-1.5l.2-.3-.5-.2-.6-.1z"
        fill="#0284c7"
      />
      <circle cx="24" cy="7.5" r="2.2" fill="#22d3ee" stroke="#0f172a" strokeWidth="1" />
      <circle cx="17.5" cy="5.5" r="1.9" fill="#38bdf8" stroke="#0f172a" strokeWidth="1" />
      <circle cx="28" cy="11.5" r="1.9" fill="#38bdf8" stroke="#0f172a" strokeWidth="1" />
      <path d="M19.3 6l2.8 1M25.5 9l1.4 1.3" stroke="#7dd3fc" strokeWidth="1.3" />
    </svg>
  );
}

export function PodmanLogoIcon({ className = 'h-7 w-7' }: IconProps) {
  return (
    <svg viewBox="0 0 32 32" fill="none" className={className} aria-hidden="true">
      <polygon points="16,2.5 27.7,9.25 27.7,22.75 16,29.5 4.3,22.75 4.3,9.25" fill="#581c87" fillOpacity="0.45" stroke="#a855f7" strokeWidth="1.6" />
      <circle cx="16" cy="15.5" r="5.2" fill="#a855f7" />
      <circle cx="10.2" cy="18.2" r="3" fill="#c084fc" />
      <circle cx="21.8" cy="18.2" r="3" fill="#c084fc" />
      <circle cx="14.3" cy="14.5" r="0.9" fill="#020617" />
      <circle cx="17.7" cy="14.5" r="0.9" fill="#020617" />
      <ellipse cx="16" cy="17.1" rx="1.6" ry="1.1" fill="#e9d5ff" />
    </svg>
  );
}

export function KubernetesLogoIcon({ className = 'h-7 w-7' }: IconProps) {
  return (
    <svg viewBox="0 0 32 32" fill="none" className={className} aria-hidden="true">
      <polygon
        points="16,2.5 26.5,7.6 29.1,19 21.8,28.1 10.2,28.1 2.9,19 5.5,7.6"
        fill="#1d4ed8"
        fillOpacity="0.35"
        stroke="#3b82f6"
        strokeWidth="1.6"
      />
      <circle cx="16" cy="16" r="5.6" stroke="#60a5fa" strokeWidth="1.8" />
      <circle cx="16" cy="16" r="2.2" fill="#93c5fd" />
      <path
        d="M16 7.4v17.2M8.4 11.7l15.2 8.6M23.6 11.7L8.4 20.3"
        stroke="#93c5fd"
        strokeWidth="1.5"
        strokeLinecap="round"
      />
    </svg>
  );
}

export function ACILogoIcon({ className = 'h-7 w-7' }: IconProps) {
  return (
    <svg viewBox="0 0 32 32" fill="none" className={className} aria-hidden="true">
      <path
        d="M9.5 23.5h14.2a5.3 5.3 0 0 0 .8-10.5A7.2 7.2 0 0 0 10.6 11a5.8 5.8 0 0 0-1.1 12.5z"
        fill="#312e81"
        fillOpacity="0.6"
        stroke="#818cf8"
        strokeWidth="1.6"
      />
      <rect x="11.5" y="14.5" width="9" height="6.5" rx="1.2" fill="#6366f1" stroke="#c7d2fe" strokeWidth="1" />
      <path d="M14.5 14.5v6.5M17.5 14.5v6.5" stroke="#c7d2fe" strokeWidth="1" />
    </svg>
  );
}

export function PortainerSyncLogoIcon({ className = 'h-7 w-7' }: IconProps) {
  return (
    <svg viewBox="0 0 32 32" fill="none" className={className} aria-hidden="true">
      <rect x="14.5" y="5" width="3" height="14" rx="0.8" fill="#34d399" />
      <rect x="9" y="12" width="4.5" height="4" rx="0.6" fill="#10b981" />
      <rect x="18.5" y="12" width="4.5" height="4" rx="0.6" fill="#22d3ee" />
      <rect x="9" y="17" width="4.5" height="3.5" rx="0.6" fill="#34d399" />
      <rect x="18.5" y="17" width="4.5" height="3.5" rx="0.6" fill="#38bdf8" />
      <path d="M4.5 21.5h23l-2.6 4.8a2 2 0 0 1-1.8 1.1H8.9a2 2 0 0 1-1.8-1.1l-2.6-4.8z" fill="#059669" stroke="#6ee7b7" strokeWidth="1.2" />
      <path d="M10 8.2l6-3.7 6 3.7" stroke="#6ee7b7" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  );
}

export function PlatformBadgeIcon({ envType, className = 'h-5 w-5' }: { envType: string; className?: string }) {
  switch (envType) {
    case 'docker_swarm':
      return <DockerSwarmLogoIcon className={className} />;
    case 'podman':
      return <PodmanLogoIcon className={className} />;
    case 'kubernetes':
      return <KubernetesLogoIcon className={className} />;
    case 'aci':
      return <ACILogoIcon className={className} />;
    case 'portainer_sync':
      return <PortainerSyncLogoIcon className={className} />;
    default:
      return <DockerLogoIcon className={className} />;
  }
}
