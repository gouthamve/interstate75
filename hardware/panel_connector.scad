// Rectangular joining plate for two HUB75 panels.
// Sits across the seam on the back of the panels, two screws into each
// panel. All sizes in mm.
//
//   openscad -o hardware/panel_connector.stl hardware/panel_connector.scad

across    = 23.5;  // hole centres across the seam (panel to panel)
along     = 63.5;  // hole centres along the seam (same panel)
hole      = 4.5;   // hole diameter (4.5 = M4 clearance; screws measure 3.8)
margin    = 6;     // hole centre to plate edge
thickness = 3;

$fn = 96;

difference() {
    linear_extrude(thickness)
        square([across + 2 * margin, along + 2 * margin], center = true);

    for (x = [-across / 2, across / 2], y = [-along / 2, along / 2])
        translate([x, y, -1]) cylinder(d = hole, h = thickness + 2);
}
