"""Facade: the workflow lives in context / scan / search / process / finalize. Kept so that `pipeline.X` still works."""
from .context import *  # noqa: F401,F403
from .context import GB, Ctx, Skip, UpToDate, effective_prefs, local_path
from .scan import scan, _scan, _register
from .search import *  # noqa: F401,F403
from .process import *  # noqa: F401,F403
from .finalize import *  # noqa: F401,F403
