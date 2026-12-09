from __future__ import annotations


class KnowledgeError(Exception):
    pass


class ProviderUnavailableError(KnowledgeError):
    pass


class ProviderFailedError(KnowledgeError):
    pass


class UnsupportedDocumentError(KnowledgeError):
    pass


class BlobMissingError(KnowledgeError):
    pass
