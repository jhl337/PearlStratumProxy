package webui

import "embed"

// Include the assets actually served by the console, not entire vendor distributions.
//
//go:embed assets/brand.svg assets/css/workspace.css assets/css/login.css assets/css/dashboard.css assets/css/workers.css
//go:embed assets/js/api.js assets/js/login.js assets/js/pool-form.js assets/js/workspace.js assets/js/certificates.js
//go:embed assets/js/dashboard.js
//go:embed assets/css/shares.css assets/js/share-manager.js assets/js/share-view.js
//go:embed assets/plugins/fontawesome-free/css/all.min.css assets/plugins/fontawesome-free/webfonts/*.woff2
//go:embed assets/plugins/jquery/jquery.min.js assets/plugins/sweetalert2/sweetalert2.min.css assets/plugins/sweetalert2/sweetalert2.all.min.js
//go:embed assets/plugins/datatables/jquery.dataTables.min.js assets/plugins/datatables-bs4/css/dataTables.bootstrap4.min.css assets/plugins/datatables-bs4/js/dataTables.bootstrap4.min.js
//go:embed assets/plugins/datatables-responsive/css/responsive.bootstrap4.min.css assets/plugins/datatables-responsive/js/dataTables.responsive.min.js
var assets embed.FS

//go:embed template/*
var pageTemplate embed.FS
