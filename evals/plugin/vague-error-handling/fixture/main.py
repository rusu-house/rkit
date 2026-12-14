import sys

from config_loader import load_config

if __name__ == "__main__":
    config = load_config(sys.argv[1])
    print(config["endpoint"], config["timeout"])
