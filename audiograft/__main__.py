import logging
import os

from .web import create_app

if __name__ == "__main__":
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s")
    app = create_app()
    port = int(os.environ.get("AUDIOGRAFT_PORT", "8201"))
    from werkzeug.serving import run_simple
    run_simple("0.0.0.0", port, app, threaded=True)
