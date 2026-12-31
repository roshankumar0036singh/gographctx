{
  description = "GoGraphCtx code graph indexer and MCP server";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";

  outputs = { self, nixpkgs }:
    let
      systems = [ "x86_64-linux" "aarch64-linux" "x86_64-darwin" "aarch64-darwin" ];
      forAllSystems = nixpkgs.lib.genAttrs systems;
      version = (builtins.fromJSON (builtins.readFile ./server.json)).version;
    in {
      packages = forAllSystems (system:
        let
          pkgs = import nixpkgs { inherit system; };
          gographctx = pkgs.buildGoModule {
            pname = "gographctx";
            inherit version;
            src = self;
            vendorHash = "sha256-DuRyHKREB95+2lZtTbxY5wHW0arHd72Cp+w5SG4ad58=";
            subPackages = [ "cmd/gographctx" ];
            env.CGO_ENABLED = "0";
            ldflags = [ "-s" "-w" "-X main.Version=${version}" ];
            checkFlags = [ "-short" ];

            meta = {
              description = "Code graph indexer and confidence-aware MCP server";
              homepage = "https://github.com/roshankumar0036singh/gographctx";
              license = pkgs.lib.licenses.mit;
              mainProgram = "gographctx";
            };
          };
        in {
          inherit gographctx;
          default = gographctx;
        });

      apps = forAllSystems (system: {
        default = {
          type = "app";
          program = "${self.packages.${system}.default}/bin/gographctx";
        };
      });
    };
}
