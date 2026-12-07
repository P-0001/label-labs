# Label Labs

A local-first YOLO labeling tool. One person opens one dataset folder at a time, labels its
images, and exports the result.

## Language

**The open folder**:
The one dataset folder the app currently has open. Its images, labels, classes and crash journal all
belong to it, and no other folder is read or written while it is open.
_Avoid_: project, workspace, dataset directory

**The current image**:
The image the user is looking at in the list. It changes as soon as navigation starts.
_Avoid_: active image, selected image

**The loaded image**:
The image whose **labels** are actually in the editor. It is the image the next save writes to, and it
can lag behind the **current image** while a navigation is still in flight.
_Avoid_: open image, displayed image

**Label**:
One labeled object in an image: a box, or a box carrying **keypoints** for pose models.
_Avoid_: box (a box is one shape a label can take)

**Keypoint**:
One body point belonging to a pose **label**, with a visibility flag.
_Avoid_: landmark, joint

**Label row**:
One line in an image's `.txt` file that records a **label**. A row is not the same thing as a label:
a file may contain rows the app cannot read, or rows in a shape it does not understand.
_Avoid_: line, entry, record

**Background sample**:
An image whose `.txt` exists but is empty: deliberately marked as containing no objects. Distinct
from an image that was never labeled.
_Avoid_: negative, empty image

**Project class**:
A class in the **open folder**'s class list. Its id is its position in that list, so removing one
renumbers the rest and every **label** that refers to them.
_Avoid_: category, tag

**Carry-forward**:
Copying the **labels** from the previous image onto the current one, clamped to its bounds.
_Avoid_: paste, clone, duplicate

**Auto-label**:
Producing **labels** by running an ONNX model over one image or the whole folder.
_Avoid_: inference, prediction, AI labeling

**Tier**:
Which inference backend runs **auto-label**: CPU, DirectML, or Windows ML. The selected tier and the
tier actually in use can differ after a fallback.
_Avoid_: provider, accelerator, device, backend

**The folder session**:
The span during which a folder stays open, including its own cancellation and its own unsaved-edit
journal. Opening a different folder ends one session and begins another; work started in the old
session must not land in the new one.
_Avoid_: connection, context, handle

**Edit lock**:
The state in which dataset-wide changes are refused because a folder-wide job is already running.
_Avoid_: busy flag, mutex, guard

**Export**:
Copying the **open folder**'s images and **label rows** into a YOLO dataset, split into train,
validation and test.
_Avoid_: dump, publish, save
