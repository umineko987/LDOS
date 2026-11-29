from __future__ import annotations

from dataclasses import dataclass
from pathlib import Path
from urllib.parse import urlsplit


@dataclass(slots=True)
class SiteInfo:
    site: str
    subcategory: str
    extractor: str
    supported: bool
    host: str


class SiteResolver:
    """Retired legacy resolver kept for compatibility without importing gallery_dl."""

    def __init__(self, gallery_repo: Path) -> None:
        self.gallery_repo = gallery_repo.resolve()

    @staticmethod
    def _plain_url(value: str) -> str:
        text = value.strip()
        lower = text.lower()
        pos = lower.find("http://")
        pos2 = lower.find("https://")
        starts = [p for p in (pos, pos2) if p >= 0]
        return text[min(starts) :] if starts else text

    @staticmethod
    def _host(value: str) -> str:
        try:
            host = (urlsplit(SiteResolver._plain_url(value)).hostname or "").lower()
        except Exception:
            host = ""
        return host[4:] if host.startswith("www.") else host

    def resolve(self, url: str) -> SiteInfo:
        host = self._host(url)
        fallback = host or "unknown"
        return SiteInfo(fallback, "", "", False, host)
